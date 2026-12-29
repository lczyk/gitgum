package litescreen

import (
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
)

// resizableScreen is a test screen whose reported terminal size can change
// under it, with an input that never EOFs so ChannelEvents stays up.
func resizableScreen(t *testing.T, height, termW, termH int) (s *Screen, setSize func(w, h int)) {
	t.Helper()
	var mu sync.Mutex
	w, h := termW, termH
	s, _, _ = newTestScreen(height, termW, termH, strings.NewReader(""))
	s.input = &fakeInputSource{} // always errNoData: readLoop polls until quit
	s.getSize = func() (int, int) {
		mu.Lock()
		defer mu.Unlock()
		return w, h
	}
	require.NoError(t, s.Init())
	return s, func(nw, nh int) {
		mu.Lock()
		defer mu.Unlock()
		w, h = nw, nh
	}
}

// REGRESSION: a resize between the size query and the end of Init was lost, as
// nothing listened for it yet. The cursor query can take 200ms, so the size is
// read after it.
func TestInit_ListensForResizesBeforeItMeasures(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	var calls []string
	s.notifyWinch = func(chan<- os.Signal) { calls = append(calls, "listen") }
	s.queryCursor = func() (int, int, []byte) {
		calls = append(calls, "cursor")
		return 1, 1, nil
	}
	s.getSize = func() (int, int) {
		calls = append(calls, "size")
		return 80, 24
	}
	require.NoError(t, s.Init())
	assert.EqualArrays(t, calls, []string{"listen", "cursor", "size"})

	s.Suspend()
	calls = nil
	require.NoError(t, s.Resume())
	assert.EqualArrays(t, calls[:2], []string{"cursor", "size"})
	s.Fini()
}

func recvResize(t *testing.T, events <-chan tcell.Event) (int, int) {
	t.Helper()
	select {
	case ev := <-events:
		er, ok := ev.(*tcell.EventResize)
		require.That(t, ok, "expected *EventResize, got %T", ev)
		return er.Size()
	case <-time.After(2 * time.Second):
		t.Fatal("no resize event")
	}
	return 0, 0
}

// SIGWINCH on an inline picker reports the new width with the picker's own
// row count, not the terminal's, and keeps the region anchored where it was.
func TestScreen_WinchInlineKeepsRowsAndAnchor(t *testing.T) {
	s, setSize := resizableScreen(t, 5, 80, 24)
	defer s.Fini()
	events := make(chan tcell.Event, 4)
	quit := make(chan struct{})
	defer close(quit)
	go s.ChannelEvents(events, quit)

	out := s.out.(interface{ String() string })
	setSize(100, 30)
	s.winch <- syscall.SIGWINCH
	w, h := recvResize(t, events)
	assert.Equal(t, w, 100)
	assert.Equal(t, h, 5)
	sw, sh := s.Size()
	assert.Equal(t, sw, 100)
	assert.Equal(t, sh, 5)
	// Bottom-anchored at Init on a 24-row terminal: yOrigin 19, which still
	// fits in 30 rows, so the region does not move.
	s.mu.Lock()
	got := out.String()
	s.mu.Unlock()
	assert.ContainsString(t, got, "\x1b[20;1H\x1b[J", "region re-cleared at the kept anchor; got %q", got)
}

// A fullscreen picker follows the terminal's full new size.
func TestScreen_WinchFullscreenTracksTerminal(t *testing.T) {
	s, setSize := resizableScreen(t, 0, 80, 24)
	defer s.Fini()
	events := make(chan tcell.Event, 4)
	quit := make(chan struct{})
	defer close(quit)
	go s.ChannelEvents(events, quit)

	setSize(100, 30)
	s.winch <- syscall.SIGWINCH
	w, h := recvResize(t, events)
	assert.Equal(t, w, 100)
	assert.Equal(t, h, 30)
}

// After a resize the whole grid is unknown, so the next Show repaints every
// cell instead of trusting the pre-resize front buffer.
func TestScreen_ShowAfterWinchRepaintsEverything(t *testing.T) {
	s, setSize := resizableScreen(t, 2, 4, 24)
	defer s.Fini()
	events := make(chan tcell.Event, 4)
	quit := make(chan struct{})
	defer close(quit)
	go s.ChannelEvents(events, quit)

	s.SetContent(0, 0, 'x', nil, tcell.StyleDefault)
	s.Show()
	setSize(4, 30)
	s.winch <- syscall.SIGWINCH
	recvResize(t, events)

	out := s.out.(interface {
		String() string
		Reset()
	})
	s.mu.Lock()
	out.Reset()
	s.mu.Unlock()
	s.SetContent(0, 0, 'x', nil, tcell.StyleDefault)
	s.Show()
	s.mu.Lock()
	got := out.String()
	s.mu.Unlock()
	term := newVT(4, 24, true).dirty()
	term.apply(t, []byte(got))
	assert.Equal(t, term.text(21), "####", "nothing above the region is touched")
	assert.Equal(t, term.text(22), "x")
	assert.Equal(t, term.text(23), "")
}
