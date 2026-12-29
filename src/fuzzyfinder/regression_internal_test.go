package fuzzyfinder

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
)

// A feed change that lands between Enter-confirmation and the caller reading
// the Result must not change which items the Result reports. Regression:
// confirmSelection captured the selection under lock but result() re-read
// f.state.items afterwards, so a change in the gap returned whatever now sat
// there instead of what was under the cursor at Enter.
func TestRegressionConfirmSnapshotBeatsFeedChange(t *testing.T) {
	f, m := NewWithMockedTerminal()
	defer m.Fini()
	require.NoError(t, f.initItems([]string{"alpha", "bravo", "charlie"}, Opt{}))
	f.state.y = 1 // cursor on "bravo"

	ids, done := f.confirmSelection()
	require.That(t, done, "confirmSelection should confirm")

	f.applyDelta(delta{
		updated: []entry{{id: 1, text: "renamed"}},
		removed: []ID{0},
	})

	res, err := f.result(ids, nil)
	require.NoError(t, err)
	assert.EqualArrays(t, []ID{1}, res.IDs)
	assert.EqualArrays(t, []string{"bravo"}, res.Items)
}

// errInitFail is what initFailScreen refuses Init with.
var errInitFail = errors.New("init boom")

// initFailScreen stands in for a terminal the picker cannot take over. The
// injected screen is what keeps the failure independent of the environment:
// with a nil term the picker builds the real /dev/tty backend, which succeeds
// whenever the suite runs from a terminal and parks the run on a live picker.
type initFailScreen struct{}

func (initFailScreen) Init() error                                                      { return errInitFail }
func (initFailScreen) Fini()                                                            {}
func (initFailScreen) Size() (int, int)                                                 { return 40, 10 }
func (initFailScreen) Clear()                                                           {}
func (initFailScreen) SetContent(x, y int, mainc rune, combc []rune, style tcell.Style) {}
func (initFailScreen) ShowCursor(x, y int)                                              {}
func (initFailScreen) Show()                                                            {}
func (initFailScreen) Sync()                                                            {}
func (initFailScreen) ChannelEvents(ch chan<- tcell.Event, quit <-chan struct{})        {}

// When initialisation fails, find() must not leak a background goroutine.
// Regression: the goroutine was spawned before initFinder and blocked on a
// channel that only closed on success, so an init error left it parked forever.
func TestRegressionNoGoroutineLeakOnInitFailure(t *testing.T) {
	src := NewFeedFrom([]string{"a", "b"})
	before := runtime.NumGoroutine()

	f := &finder{}
	_, err := f.find(context.Background(), src, Opt{Screen: initFailScreen{}})
	assert.Error(t, err, errInitFail)

	// No goroutine may outlive the failed init.
	assert.Eventually(t, func() bool {
		return runtime.NumGoroutine() <= before
	}, time.Second, 10*time.Millisecond, "goroutine leaked after init failure")
}

// The resize handler must recompute cursorY with the same page size the rest of
// the picker uses. Regression: after the number-line was merged into the prompt
// row, chrome above the items became 1 row (2 with a header), but the resize
// branch still subtracted 2 (3 with a header) -- an off-by-one page size that
// misaligned the cursor until the next scroll key.
func TestRegressionResizePageSizeOffByOne(t *testing.T) {
	f, m := NewWithMockedTerminal() // 60x10
	items := make([]string, 30)
	for i := range items {
		items[i] = fmt.Sprintf("i%02d", i)
	}
	require.NoError(t, f.initItems(items, Opt{}))
	f.state.y = 10
	f.state.cursorY = 1

	// Resize to height 12: chrome above items is 1 row, so page size is 11 and
	// the cursored item at y=10 sits on in-page row 10 (10 % 11), not 0.
	m.SetSize(60, 12)
	require.NoError(t, m.PostEvent(tcell.NewEventResize(60, 12)))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, f.readKey(ctx))

	assert.Equal(t, 10, f.state.cursorY)
}

// negRuneMask (query-line negation highlight) must match how matching.parse
// decides what is a negated term. Regression: it highlighted a bare "!" that
// parse ignores, and split terms only on space/tab while parse uses
// strings.Fields (all Unicode whitespace).
func TestRegressionNegRuneMaskParityWithParse(t *testing.T) {
	// A lone "!" is not a negated term -> not highlighted.
	assert.Nil(t, negRuneMask([]rune("!"), true))
	assert.Nil(t, negRuneMask([]rune("foo ! bar"), true))

	// A non-breaking space (U+00A0) is a strings.Fields separator, so the "!bc"
	// term after it is recognised and highlighted.
	got := negRuneMask([]rune("a"+"\u00a0"+"!bc"), true)
	want := []bool{false, false, true, true, true} // a, NBSP, !, b, c
	assert.EqualArrays(t, want, got)
}

// repaintScreen counts which flush path the picker took. ChannelEvents parks
// until the test releases it, so the picker stays open for a whole
// measurement window without any key ever arriving.
type repaintScreen struct {
	mu           sync.Mutex
	shows, syncs int
	release      chan struct{}
}

func newRepaintScreen() *repaintScreen {
	return &repaintScreen{release: make(chan struct{})}
}

func (s *repaintScreen) Init() error                                                      { return nil }
func (s *repaintScreen) Fini()                                                            {}
func (s *repaintScreen) Size() (int, int)                                                 { return 40, 10 }
func (s *repaintScreen) Clear()                                                           {}
func (s *repaintScreen) SetContent(x, y int, mainc rune, combc []rune, style tcell.Style) {}
func (s *repaintScreen) ShowCursor(x, y int)                                              {}
func (s *repaintScreen) Show()                                                            { s.mu.Lock(); s.shows++; s.mu.Unlock() }
func (s *repaintScreen) Sync()                                                            { s.mu.Lock(); s.syncs++; s.mu.Unlock() }

func (s *repaintScreen) ChannelEvents(ch chan<- tcell.Event, quit <-chan struct{}) { <-s.release }

func (s *repaintScreen) counts() (shows, syncs int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shows, s.syncs
}

// A full repaint is the expensive path (whole grid re-emitted); it must run
// only when something asked for one. Regression: aggressive mode took it on
// every single frame, so the picker pushed tens of KB at the redraw rate and
// the cursor spent a visible slice of each frame hidden -- a blinking caret
// for as long as the picker was open.
func TestRegressionRepaintOnlyWhenRequested(t *testing.T) {
	t.Parallel()

	scr := newRepaintScreen()
	f := &finder{term: scr, eventCh: make(chan struct{}, 1)}

	for range 3 {
		f.flush()
	}
	shows, syncs := scr.counts()
	assert.Equal(t, syncs, 0)
	assert.Equal(t, shows, 3)

	// A request wakes the draw loop and is spent by exactly one frame; the
	// frames after it drop back to the cheap diff path.
	f.requestRepaint()
	select {
	case <-f.eventCh:
	default:
		t.Fatal("requestRepaint should wake the draw loop")
	}
	f.flush()
	f.flush()
	shows, syncs = scr.counts()
	assert.Equal(t, syncs, 1)
	assert.Equal(t, shows, 4)
}

// End-to-end companion to the above: with RedrawAggressive set and a feed
// that never changes, repaints must arrive on repaintInterval, not at frame
// rate. The bound is deliberately loose -- a loaded machine produces fewer
// ticks, never more -- but still an order of magnitude under the repaint per
// 30ms tick the old code emitted.
func TestRegressionAggressiveRepaintCadence(t *testing.T) {
	t.Parallel()

	const window = 500 * time.Millisecond

	scr := newRepaintScreen()
	defer close(scr.release)

	ctx, cancel := context.WithTimeout(context.Background(), window)
	defer cancel()

	f := &finder{}
	_, err := f.find(ctx, NewFeedFrom([]string{"alpha", "beta"}), Opt{
		Screen:           scr,
		RedrawAggressive: true,
	})
	require.That(t, errors.Is(err, context.DeadlineExceeded), "picker should end on ctx deadline, got %v", err)

	_, syncs := scr.counts()
	maxExpected := int(window/repaintInterval) + 2
	assert.That(t, syncs >= 1, "expected at least one repaint in %v, got %d", window, syncs)
	assert.That(t, syncs <= maxExpected, "expected at most %d repaints in %v, got %d", maxExpected, window, syncs)
}

// A quiet feed is not evidence that the producer has exited: its stdout
// (our items) and its stderr (the bytes that tear us) are independent, and
// `find / -name '*.foo'` spends most of its life matching nothing while still
// printing permission errors. So repaints must keep running on cadence even
// though nothing new arrives -- exactly the case this exercises.
func TestRepaintContinuesWhileFeedIsStill(t *testing.T) {
	t.Parallel()

	const window = 700 * time.Millisecond

	scr := newRepaintScreen()
	defer close(scr.release)

	ctx, cancel := context.WithTimeout(context.Background(), window)
	defer cancel()

	// The feed never changes, so nothing but the repaint ticker can drive a
	// full repaint.
	f := &finder{}
	_, err := f.find(ctx, NewFeedFrom([]string{"alpha"}), Opt{
		Screen:           scr,
		RedrawAggressive: true,
	})
	require.That(t, errors.Is(err, context.DeadlineExceeded), "picker should end on ctx deadline, got %v", err)

	_, syncs := scr.counts()
	assert.That(t, syncs >= 2, "repaints must continue on a still feed; got %d in %v", syncs, window)
}

// The draw timer can't be joined at shutdown -- Stop doesn't wait for an
// AfterFunc that has already begun -- so teardown has to be able to drop a
// frame that is only just starting.
func TestRegressionFiniTermDropsQueuedFrames(t *testing.T) {
	t.Parallel()

	scr := newRepaintScreen()
	f := &finder{term: scr, ownTerm: true}

	f.finiTerm()
	f.drawNow() // a frame the timer had already queued

	shows, syncs := scr.counts()
	assert.Equal(t, shows, 0)
	assert.Equal(t, syncs, 0)

	f.finiTerm() // idempotent
}

// lifecycleScreen flags any draw that reaches the screen after Fini, and
// delivers a single Enter once the picker has been up long enough for the
// feed to have queued redraws behind it.
type lifecycleScreen struct {
	mu        sync.Mutex
	finished  bool
	lateDraws int
	openFor   time.Duration
	finiFor   time.Duration
}

func (s *lifecycleScreen) Init() error      { return nil }
func (s *lifecycleScreen) Size() (int, int) { return 40, 10 }
func (s *lifecycleScreen) Clear()           {}
func (s *lifecycleScreen) SetContent(x, y int, mainc rune, combc []rune, style tcell.Style) {
}
func (s *lifecycleScreen) ShowCursor(x, y int) {}
func (s *lifecycleScreen) Show()               { s.note() }
func (s *lifecycleScreen) Sync()               { s.note() }

func (s *lifecycleScreen) Fini() {
	s.mu.Lock()
	s.finished = true
	s.mu.Unlock()
	// Teardown is not instant: litescreen writes its restore sequence, waits
	// for its read loop to exit, then closes fds. Holding here is what gives a
	// racing redraw somewhere to land -- without it the window is too narrow
	// to hit and the test passes against the bug it is meant to catch.
	time.Sleep(s.finiFor)
}

func (s *lifecycleScreen) note() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		s.lateDraws++
	}
}

func (s *lifecycleScreen) late() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lateDraws
}

func (s *lifecycleScreen) ChannelEvents(ch chan<- tcell.Event, quit <-chan struct{}) {
	time.Sleep(s.openFor)
	ch <- tcell.NewEventKey(tcell.KeyEnter, rune(tcell.KeyEnter), tcell.ModNone)
}

// No frame may reach the screen after it has been handed back. Regression: the
// screen was torn down by a defer inside runLoop, which returns while find's
// resync and event goroutines are still live and still queueing redraws --
// find only cancelled them afterwards. A redraw drained from that queue in the
// gap wrote cursor moves and SGR onto a terminal already restored to cooked
// mode, corrupting whatever the shell printed next.
func TestRegressionNoDrawAfterFini(t *testing.T) {
	t.Parallel()

	for range 5 {
		scr := &lifecycleScreen{
			openFor: 40 * time.Millisecond,
			finiFor: 20 * time.Millisecond,
		}
		src := NewFeed()
		src.Add("alpha")

		// Keep the feed moving so the event goroutine is still queueing
		// redraws as the picker tears down.
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				case <-time.After(time.Millisecond):
					src.Add(fmt.Sprintf("item%d", i))
				}
			}
		}()

		f := &finder{}
		_, err := f.find(context.Background(), src, Opt{Screen: scr})
		close(stop)
		<-done

		// Let anything that outlived the run take its shot.
		time.Sleep(20 * time.Millisecond)
		require.NoError(t, err)
		require.Equal(t, scr.late(), 0)
	}
}

// Keys the finder has no binding for must not type anything. Regression: the
// fallthrough inserted whatever rune the event carried, and tcell puts the
// lowercase letter on every Ctrl-letter event, so Ctrl-G typed a g and Alt-x
// typed an x.
func TestRegressionUnboundKeysDoNotType(t *testing.T) {
	f, m := NewWithMockedTerminal()
	defer m.Fini()
	require.NoError(t, f.initItems([]string{"a"}, Opt{}))
	ch := make(chan tcell.Event, 8)
	f.termEventsChan = ch

	ch <- tcell.NewEventKey(tcell.KeyCtrlG, 'g', tcell.ModCtrl)
	ch <- tcell.NewEventKey(tcell.KeyRune, 'x', tcell.ModAlt)
	ch <- tcell.NewEventKey(tcell.KeyCtrlSpace, 0, tcell.ModCtrl)
	ch <- tcell.NewEventKey(tcell.KeyRune, 'y', tcell.ModNone)
	for range 4 {
		require.NoError(t, f.readKey(context.Background()))
	}
	assert.Equal(t, string(f.state.input), "y")
}

// Keys that act on the match list must act on matches for the query as typed.
// Regression: filtering runs on a background goroutine, so a key arriving
// before it caught up used the previous matches: Enter confirmed an item that
// doesn't match the query.
func TestRegressionKeysActOnMatchesForTheTypedQuery(t *testing.T) {
	// No event loop runs here, so the background filter never catches up.
	typeQuery := func(t *testing.T, f *finder, m *TerminalMock) {
		for _, r := range "needle" {
			m.InjectKey(tcell.KeyRune, r, tcell.ModNone)
			require.NoError(t, f.readKey(context.Background()))
		}
	}
	items := []string{"alpha", "bravo", "needle"}

	t.Run("enter", func(t *testing.T) {
		f, m := NewWithMockedTerminal()
		defer m.Fini()
		require.NoError(t, f.initItems(items, Opt{}))
		typeQuery(t, f, m)

		m.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
		assert.Error(t, f.readKey(context.Background()), errEntered)
		ids, done := f.confirmSelection()
		require.That(t, done, "confirmSelection should confirm")
		assert.EqualArrays(t, ids, []ID{2})
	})

	t.Run("tab", func(t *testing.T) {
		f, m := NewWithMockedTerminal()
		defer m.Fini()
		f.multi = true
		require.NoError(t, f.initItems(items, Opt{Multi: true}))
		typeQuery(t, f, m)

		m.InjectKey(tcell.KeyTab, 0, tcell.ModNone)
		require.NoError(t, f.readKey(context.Background()))
		_, picked := f.state.selection[2]
		assert.That(t, picked, "tab should toggle the matching item")
		assert.Len(t, f.state.selection, 1)
	})

	for _, key := range []tcell.Key{
		tcell.KeyUp, tcell.KeyCtrlK, tcell.KeyCtrlP,
		tcell.KeyDown, tcell.KeyCtrlJ, tcell.KeyCtrlN,
		tcell.KeyPgUp, tcell.KeyCtrlB, tcell.KeyPgDn, tcell.KeyCtrlF,
	} {
		t.Run(tcell.KeyNames[key], func(t *testing.T) {
			f, m := NewWithMockedTerminal()
			defer m.Fini()
			require.NoError(t, f.initItems(items, Opt{}))
			typeQuery(t, f, m)

			m.InjectKey(key, 0, tcell.ModNone)
			require.NoError(t, f.readKey(context.Background()))
			assert.EqualArrays(t, f.state.matched, []int{2})
			assert.Equal(t, f.state.y, 0)
		})
	}
}

// Items arriving before the filter catches up are matched like the rest of
// the list, not against the newer input: retyping the old query must not
// leave them matched for the one in between.
func TestRegressionDeltaMatchesTheListItJoins(t *testing.T) {
	f, m := NewWithMockedTerminal()
	defer m.Fini()
	require.NoError(t, f.initItems([]string{"apple", "avocado"}, Opt{Query: "a"}))

	f.state.input = []rune("b")
	f.applyDelta(delta{
		added:   []entry{{id: 2, text: "bbb"}},
		updated: []entry{{id: 1, text: "bob"}},
	})
	f.state.input = []rune("a")

	m.InjectKey(tcell.KeyDown, 0, tcell.ModNone)
	require.NoError(t, f.readKey(context.Background()))
	assert.EqualArrays(t, f.state.matched, []int{0})
}

// A wide rune in the prompt fills two columns and a variation selector none.
// Regression: the prompt moved one column per rune, so the rune after a wide
// one was lost and the query started inside the prompt.
func TestRegressionPromptMovesByDisplayWidth(t *testing.T) {
	cases := map[string]struct {
		first, prompt string
		xAt, queryAt  int
	}{
		"wide":       {"\u65e5", "\u65e5x> ", 2, 5},
		"zero width": {"#", "#\ufe0fx> ", 1, 4},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, m := NewWithMockedTerminal()
			defer m.Fini()
			require.NoError(t, f.initItems([]string{"item"}, Opt{Prompt: tc.prompt, Query: "q"}))
			f._draw()

			_, height := m.Size()
			at := func(col int) string {
				cell, _, _ := m.Get(col, height-1)
				return cell
			}
			start := 0
			for at(start) != tc.first {
				start++
				require.That(t, start < 60, "prompt not found")
			}
			assert.Equal(t, at(start+tc.xAt), "x")
			assert.Equal(t, at(start+tc.queryAt), "q")
		})
	}
}

// Narrowing the list can pull the cursor back to an earlier item, and its row
// on the page has to follow. Regression: the row was left where it was, so the
// next page jump landed on the wrong item.
func TestRegressionCursorRowFollowsAShrinkingList(t *testing.T) {
	items := make([]string, 30)
	for i := range items {
		items[i] = "other"
		if i < 11 {
			items[i] = "match"
		}
	}
	f := newDeltaFinder(t, items, false)
	f.state.pageSize = 9
	f.state.y, f.state.cursorY = 12, 3

	f.state.input = []rune("match")
	f.filter()

	assert.Equal(t, f.state.y, 10)
	assert.Equal(t, f.state.cursorY, 1)
}

// Regression: with no room for items, a row just off the screen counted as
// the first item's.
func TestRegressionNoItemOffTheScreen(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		f := newDeltaFinder(t, []string{"a"}, false)
		f.opt = &Opt{Reverse: reverse}
		for _, row := range []int{-1, 0, 1} {
			_, ok := f.matchAtLocked(row, 1, 1)
			assert.That(t, !ok, "row %d, reverse %v", row, reverse)
		}
	}
}

// The list can change under a held button. Regression: the release picked
// whatever had moved into the row.
func TestRegressionItemMovesUnderTheButton(t *testing.T) {
	const height, page = 10, 9
	press := tcell.NewEventMouse(5, 8, tcell.Button1, tcell.ModNone)
	release := tcell.NewEventMouse(5, 8, tcell.ButtonNone, tcell.ModNone)
	f := newDeltaFinder(t, []string{"first", "second"}, false)

	assert.NoError(t, f.mouseLocked(press, height, page))
	f.applyDelta(delta{removed: []ID{0}})
	assert.NoError(t, f.mouseLocked(release, height, page))

	assert.NoError(t, f.mouseLocked(press, height, page))
	assert.Error(t, f.mouseLocked(release, height, page), errEntered)
}
