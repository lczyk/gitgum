package litescreen

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
)

func TestParseMouse(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seq     string
		x, y    int
		buttons tcell.ButtonMask
		mod     tcell.ModMask
	}{
		{"left press", "[<0;1;1M", 0, 0, tcell.Button1, 0},
		{"middle press", "[<1;10;5M", 9, 4, tcell.Button3, 0},
		{"right press", "[<2;10;5M", 9, 4, tcell.Button2, 0},
		{"release", "[<0;10;5m", 9, 4, tcell.ButtonNone, 0},
		{"left drag", "[<32;300;200M", 299, 199, tcell.Button1, 0},
		{"motion", "[<35;3;4M", 2, 3, tcell.ButtonNone, 0},
		{"wheel up", "[<64;3;4M", 2, 3, tcell.WheelUp, 0},
		{"wheel down", "[<65;3;4M", 2, 3, tcell.WheelDown, 0},
		{"wheel left", "[<66;3;4M", 2, 3, tcell.WheelLeft, 0},
		{"wheel right", "[<67;3;4M", 2, 3, tcell.WheelRight, 0},
		{"shift", "[<4;3;4M", 2, 3, tcell.Button1, tcell.ModShift},
		{"alt", "[<8;3;4M", 2, 3, tcell.Button1, tcell.ModAlt},
		{"ctrl wheel", "[<80;3;4M", 2, 3, tcell.WheelUp, tcell.ModCtrl},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ev, ok := parseEvent(0x1b, preloaded([]byte(tc.seq)...)).(*tcell.EventMouse)
			require.That(t, ok, "not a mouse event")
			x, y := ev.Position()
			assert.Equal(t, x, tc.x)
			assert.Equal(t, y, tc.y)
			assert.Equal(t, ev.Buttons(), tc.buttons)
			assert.Equal(t, ev.Modifiers(), tc.mod)
		})
	}
}

func TestParseMouse_Malformed(t *testing.T) {
	for _, seq := range []string{
		"[<M", "[<0M", "[<0;1M", "[<0;1;1;1M", "[<0;0;1M", "[<0;1;0M", "[<;1;1M", "[<-1;1;1M",
		"[<0;1;99999999999999999999M", "[<x;1;1M",
		"[<64;1;1m",  // a wheel isn't released
		"[<128;1;1M", // side buttons
	} {
		assert.Nil(t, parseEvent(0x1b, preloaded([]byte(seq)...)), seq)
	}
}

func mouseAt(x, y int, b tcell.ButtonMask) *tcell.EventMouse {
	return tcell.NewEventMouse(x, y, b, tcell.ModNone)
}

func TestLocateMouse_Inline(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	require.NoError(t, s.Init())
	defer s.Fini()
	s.EnableMouse()
	require.Equal(t, s.yOrigin, 19)

	for _, step := range []struct {
		name    string
		y       int // on the terminal
		buttons tcell.ButtonMask
		want    int // on the grid
		dropped bool
	}{
		{name: "press inside", y: 21, buttons: tcell.Button1, want: 2},
		{name: "drag out over the top", y: 10, buttons: tcell.Button1, want: -9},
		{name: "release out there", y: 10, buttons: tcell.ButtonNone, want: -9},
		{name: "move on out there", y: 11, buttons: tcell.ButtonNone, dropped: true},
		{name: "press outside", y: 18, buttons: tcell.Button1, dropped: true},
		{name: "wheel outside", y: 18, buttons: tcell.WheelUp, dropped: true},
		{name: "wheel on the first row", y: 19, buttons: tcell.WheelUp, want: 0},
		{name: "a wheel holds nothing", y: 18, buttons: tcell.ButtonNone, dropped: true},
		{name: "wheel on the last row", y: 23, buttons: tcell.WheelDown, want: 4},
	} {
		ev := s.locateMouse(mouseAt(7, step.y, step.buttons))
		if step.dropped {
			assert.That(t, ev == nil, "%s: should be dropped", step.name)
			continue
		}
		require.That(t, ev != nil, "%s: dropped", step.name)
		x, y := ev.(*tcell.EventMouse).Position()
		assert.Equal(t, x, 7, step.name)
		assert.Equal(t, y, step.want, step.name)
		assert.Equal(t, ev.(*tcell.EventMouse).Buttons(), step.buttons, step.name)
	}
}

// Reports can still arrive with the mouse off, from before it was turned off
// or from a mode a killed program left on.
func TestLocateMouse_DroppedWhenOff(t *testing.T) {
	s, _, _ := newTestScreen(0, 80, 24, strings.NewReader(""))
	require.NoError(t, s.Init())
	defer s.Fini()

	assert.That(t, s.locateMouse(mouseAt(1, 1, tcell.Button1)) == nil, "never enabled")
	s.EnableMouse()
	assert.That(t, s.locateMouse(mouseAt(1, 1, tcell.Button1)) != nil, "enabled")
	s.DisableMouse()
	assert.That(t, s.locateMouse(mouseAt(1, 1, tcell.ButtonNone)) == nil, "disabled")
}

// A button pressed outside an inline region is not followed out of it again.
func TestLocateMouse_DragFromOutside(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	s.input = &gatedInput{}
	s.EnableMouse()
	require.NoError(t, s.Init())
	defer s.Fini()
	above, in := s.yOrigin-1, s.yOrigin
	seen := func(y int, b tcell.ButtonMask) bool { return s.locateMouse(mouseAt(1, y, b)) != nil }
	assert.That(t, !seen(above, tcell.Button1), "the press")
	assert.That(t, seen(in, tcell.Button1), "a move inside")
	assert.That(t, !seen(above, tcell.Button1), "a move back out")
	assert.That(t, !seen(above, tcell.ButtonNone), "the release")
	assert.That(t, seen(in, tcell.Button1), "a press inside")
	assert.That(t, seen(above, tcell.ButtonNone), "its release outside")
}

func TestLocateMouse_DroppedWhileSuspended(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	s.input = &gatedInput{}
	s.EnableMouse()
	require.NoError(t, s.Init())
	defer s.Fini()
	require.NoError(t, s.Suspend())
	assert.That(t, s.locateMouse(mouseAt(1, 21, tcell.Button1)) == nil, "read before Suspend, handled after")
	require.NoError(t, s.Resume())
	assert.That(t, s.locateMouse(mouseAt(1, 1, tcell.ButtonNone)) == nil, "that press must not count as held")
}

func TestScreen_MouseMode(t *testing.T) {
	const (
		buttons = "\x1b[?1000h\x1b[?1006h"
		drag    = "\x1b[?1002h\x1b[?1006h"
		motion  = "\x1b[?1003h\x1b[?1006h"
		off     = "\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l"
	)
	s, out, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	s.input = &gatedInput{}
	took := func(what, want string, do func()) {
		t.Helper()
		out.Reset()
		do()
		assert.Equal(t, out.String(), want, what)
	}

	took("before Init it is only remembered", "", func() { s.EnableMouse(tcell.MouseButtonEvents) })
	require.NoError(t, s.Init())
	assert.ContainsString(t, out.String(), buttons)

	took("already on", "", func() { s.EnableMouse(tcell.MouseButtonEvents) })
	took("more events", off+drag, func() { s.EnableMouse(tcell.MouseButtonEvents, tcell.MouseDragEvents) })
	took("no flags asks for all of them", off+motion, func() { s.EnableMouse() })

	out.Reset()
	require.NoError(t, s.Suspend())
	assert.ContainsString(t, out.String(), off, "the child gets a clean terminal")
	took("while suspended it is only remembered", "", func() { s.EnableMouse(tcell.MouseDragEvents) })
	require.NoError(t, s.Resume())
	assert.ContainsString(t, out.String(), drag)

	took("off", off, s.DisableMouse)
	took("already off", "", s.DisableMouse)
	s.EnableMouse()
	out.Reset()
	s.Fini()
	assert.ContainsString(t, out.String(), off)
	took("after Fini", "", func() { s.EnableMouse(tcell.MouseButtonEvents) })
}

// Reports come out of ChannelEvents in order with the keys around them.
func TestScreen_MouseEvents(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader("a\x1b[<0;3;2M\x1b[<0;3;21M\x1b[<0;3;21mb"))
	s.EnableMouse()
	require.NoError(t, s.Init())
	defer s.Fini()
	events := make(chan tcell.Event, 8)
	s.ChannelEvents(events, nil)
	close(events)

	var got []string
	for ev := range events {
		switch ev := ev.(type) {
		case *tcell.EventKey:
			got = append(got, string(ev.Rune()))
		case *tcell.EventMouse:
			x, y := ev.Position()
			require.Equal(t, x, 2)
			require.Equal(t, y, 1)
			got = append(got, map[tcell.ButtonMask]string{tcell.Button1: "press", tcell.ButtonNone: "release"}[ev.Buttons()])
		}
	}
	// the press on row 2 is above the region
	assert.EqualArrays(t, got, []string{"a", "press", "release", "b"})
}

func TestHandBack_DiscardsLateReports(t *testing.T) {
	for _, mouse := range []string{"on", "just turned off", "never on", "off before Init"} {
		s, out, restored := newTestScreen(5, 80, 24, strings.NewReader(""))
		discarded := 0
		s.discardInput = func() {
			discarded++
			assert.ContainsString(t, out.String(), mouseOff, "the mouse must be off by now")
			assert.That(t, !*restored, "must come before the terminal echoes again")
		}
		if mouse == "off before Init" {
			s.EnableMouse()
			s.DisableMouse()
		}
		require.NoError(t, s.Init())
		on := mouse == "on" || mouse == "just turned off"
		if on {
			s.EnableMouse()
		}
		if mouse == "just turned off" {
			s.DisableMouse()
		}
		s.Fini()
		assert.Equal(t, discarded == 1, on, mouse)
	}
}

// REGRESSION: readLoop was still running next to discardInput, so each could
// read half a report. The half that readLoop got then looked typed.
func TestHandBack_OnlyOneReaderOfLateReports(t *testing.T) {
	in, _ := pipeInput(t)
	in.teardown()
	s, _, _ := newTestScreen(5, 80, 24, nil)
	s.input = in
	discarded := false
	s.discardInput = func() {
		discarded = true
		assert.That(t, s.readStop == nil, "the reader must have stopped by now")
	}
	require.NoError(t, s.Init())
	s.EnableMouse()
	s.Fini()
	assert.That(t, discarded, "drained")
}

func TestDiscardInput(t *testing.T) {
	in, pw := pipeInput(t)
	pw.WriteString("\x1b[<35;1;1M")
	go func() {
		time.Sleep(5 * time.Millisecond)
		pw.WriteString("\x1b[<35;2;1M")
	}()
	start := time.Now()
	discardInput(in.fd)
	assert.That(t, time.Since(start) < time.Second, "took %v", time.Since(start))
	_, err := in.read(make([]byte, 64))
	assert.Error(t, err, errNoData)
}

// A terminal that never goes quiet must not hold up the exit.
func TestDiscardInput_GivesUp(t *testing.T) {
	in, pw := pipeInput(t)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
				pw.WriteString("x")
			}
		}
	}()
	start := time.Now()
	discardInput(in.fd)
	assert.That(t, time.Since(start) < time.Second, "took %v", time.Since(start))
}
