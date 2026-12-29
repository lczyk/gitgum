package fuzzyfinder

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
)

// send feeds events to the picker one by one. A string is typed rune by rune,
// and a tcell.Key is pressed.
func send(t *testing.T, f *finder, events ...any) {
	t.Helper()
	for _, ev := range events {
		ch := make(chan tcell.Event, 1)
		f.termEventsChan = ch
		switch ev := ev.(type) {
		case string:
			for _, r := range ev {
				send(t, f, tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone))
			}
			continue
		case tcell.Key:
			ch <- tcell.NewEventKey(ev, 0, tcell.ModNone)
		case tcell.Event:
			ch <- ev
		}
		require.NoError(t, f.readKey(context.Background()))
	}
}

// promptRow returns what the prompt row shows, and the column of the cursor.
func promptRow(f *finder, scr *gridScreen) (string, int) {
	f._draw()
	var b strings.Builder
	for x := 0; x < scr.w; x++ {
		c := scr.cells[[2]int{x, scr.h - 1}]
		if c == "" {
			c = " "
		}
		b.WriteString(c)
		x += max(grapheme.Width(c), 1) - 1
	}
	return strings.TrimRight(b.String(), " "), scr.cx
}

// REGRESSION: the width check ignored the prompt, so a long query ran off the
// edge, cursor and all, and what didn't fit after that was refused.
func TestQuery_ScrollsWithTheCursor(t *testing.T) {
	f, scr := newGridFinder(t, Opt{}, "item")
	scr.w = 27
	check := func(row string, cursor int) {
		t.Helper()
		got, cx := promptRow(f, scr)
		assert.Equal(t, got, "1/1  page 1/1  > "+row)
		assert.Equal(t, cx, cursor)
	}
	send(t, f, "0123456789abcdef")
	assert.Equal(t, string(f.state.input), "0123456789abcdef")
	check("789abcdef", 26)
	send(t, f, tcell.KeyLeft, tcell.KeyLeft)
	check("789abcdef", 24)
	send(t, f, tcell.KeyHome)
	check("0123456789", 17)
	send(t, f, tcell.KeyRight)
	check("0123456789", 18)
	send(t, f, tcell.KeyEnd)
	check("789abcdef", 26)
	send(t, f, tcell.KeyBackspace2, tcell.KeyBackspace2)
	check("56789abcd", 26)
}

// REGRESSION: a narrower window cut the end of the query off for good.
func TestQuery_SurvivesANarrowWindow(t *testing.T) {
	f, scr := newGridFinder(t, Opt{}, "item")
	send(t, f, "0123456789abcdef")
	for _, w := range []int{27, 6, 2, 1} {
		scr.w = w
		send(t, f, tcell.NewEventResize(w, scr.h))
		_, cx := promptRow(f, scr)
		assert.Equal(t, cx, w-1)
	}
	assert.Equal(t, string(f.state.input), "0123456789abcdef")
	assert.Equal(t, f.state.x, 16)
}

// REGRESSION: behind a long prompt there was no room to see the query at all.
func TestQuery_GetsRoomBeforeCountsAndPrompt(t *testing.T) {
	f, scr := newGridFinder(t, Opt{Prompt: "switch to: "}, "item")
	send(t, f, "abc")
	for _, tc := range []struct {
		w    int
		want string
	}{
		{36, "1/1  page 1/1  switch to: abc"},
		{35, "1/1  switch to: abc"},
		{26, "1/1  switch to: abc"},
		{25, "  switch to: abc"},
		{23, "  switch to: abc"},
		{18, "  swit..abc"},
		{12, "  abc"},
	} {
		scr.w = tc.w
		got, cx := promptRow(f, scr)
		assert.Equal(t, got, tc.want)
		assert.Equal(t, cx, len(tc.want), "%d columns", tc.w)
	}
}

func TestQuery_AlwaysOnTheScreen(t *testing.T) {
	alphabet := []string{"a", " ", "\u4e16", astronaut, acuteE, "\u2764\ufe0f", "!", "\u200b"}
	keys := []tcell.Key{tcell.KeyLeft, tcell.KeyRight, tcell.KeyHome, tcell.KeyEnd, tcell.KeyDelete, tcell.KeyBackspace2, tcell.KeyCtrlW, tcell.KeyCtrlU}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		f, scr := newGridFinder(t, Opt{Prompt: strings.Repeat([]string{"p", "\t"}[rng.IntN(2)], rng.IntN(20)) + "> ", Negate: true}, "item")
		for range 60 {
			if rng.IntN(3) > 0 {
				send(t, f, alphabet[rng.IntN(len(alphabet))])
			} else {
				send(t, f, keys[rng.IntN(len(keys))])
			}
			scr.w = 4 + rng.IntN(40)
			row, cx := promptRow(f, scr)
			require.That(t, cx >= 2 && cx < scr.w, "cursor at %d of %d", cx, scr.w)
			for at, c := range scr.cells {
				require.That(t, at[0] >= 0 && at[0]+max(grapheme.Width(c), 1) <= scr.w, "%q at %v of %d", c, at, scr.w)
			}
			if x := f.state.x; x < len(f.state.input) {
				under := string(f.state.input[x : x+firstClusterLen(f.state.input[x:])])
				if grapheme.Width(under) == 0 {
					continue
				}
				got := scr.cells[[2]int{cx, scr.h - 1}]
				require.Equal(t, got, under, "under the cursor in %q", row)
			}
		}
	}
}

// REGRESSION: pasting two lines picked an item at the first line end.
func TestQuery_PastedLinesAreWords(t *testing.T) {
	paste := func(on bool) tcell.Event { return tcell.NewEventPaste(on) }
	for _, tc := range []struct {
		name string
		in   []any
		want string
	}{
		{"line ends", []any{"foo", tcell.KeyEnter, tcell.KeyCtrlJ, "bar"}, "foo bar"},
		{"indented", []any{"foo", tcell.KeyEnter, "  bar"}, "foo  bar"},
		{"tab", []any{"foo", tcell.KeyTab, "bar"}, "foo bar"},
		{"end of the last line", []any{"foo", tcell.KeyEnter}, "foo"},
		{"other keys", []any{"foo", tcell.KeyCtrlU, tcell.KeyUp, tcell.KeyBackspace2, "bar"}, "foobar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newGridFinder(t, Opt{}, "foo", "foo bar")
			f.multi, f.state.selection = true, map[ID]int{}
			send(t, f, paste(true))
			send(t, f, tc.in...)
			send(t, f, paste(false))
			assert.Equal(t, string(f.state.input), tc.want)
			assert.Equal(t, len(f.state.selection), 0)
			send(t, f, tcell.KeyCtrlU)
			assert.Equal(t, string(f.state.input), "", "keys work again after the paste")
		})
	}
	// a line end at the end of a paste, before other text
	f, _ := newGridFinder(t, Opt{}, "a")
	send(t, f, "bar", tcell.KeyHome, paste(true), "foo", tcell.KeyEnter, paste(false))
	assert.Equal(t, string(f.state.input), "foo bar")

	// before an accent, which the first pasted letter must not take
	f, _ = newGridFinder(t, Opt{}, "a")
	f.state.input = []rune("\u0301b")
	send(t, f, paste(true), "ex", paste(false), "y")
	assert.Equal(t, string(f.state.input), "ex\u0301yb")

	// an abort still works if the end of a paste never comes
	f, _ = newGridFinder(t, Opt{}, "a")
	send(t, f, paste(true))
	ch := make(chan tcell.Event, 1)
	f.termEventsChan = ch
	ch <- tcell.NewEventKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)
	assert.Error(t, f.readKey(context.Background()), ErrAbort)
}

// REGRESSION: with enough keys waiting to be filtered, the next one blocked for
// good if the picker was cancelled meanwhile, and the terminal stayed raw.
func TestReadKey_DoesNotWaitForTheFilter(t *testing.T) {
	f, _ := newGridFinder(t, Opt{}, "item")
	done := make(chan struct{})
	go func() {
		defer close(done)
		send(t, f, strings.Repeat("a", 100))
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("readKey blocks")
	}
}

// REGRESSION: ctrl-w read the query from the start again for every character.
func TestQuery_LongPasteStaysFast(t *testing.T) {
	const n = 50_000
	f, _ := newGridFinder(t, Opt{}, "item")
	send(t, f, "b", tcell.KeyHome)
	start := time.Now()
	send(t, f, tcell.NewEventPaste(true), strings.Repeat("a", n), tcell.NewEventPaste(false))
	assert.Equal(t, len(f.state.input), n+1)
	send(t, f, tcell.KeyCtrlW)
	assert.Equal(t, string(f.state.input), "b")
	assert.That(t, time.Since(start) < 5*time.Second, "took %v", time.Since(start))
}

// REGRESSION: an item selected with Tab that became unselectable later was
// still part of the result.
func TestRegressionSelectedItemBecomesUnselectable(t *testing.T) {
	f := newDeltaFinder(t, []string{"a", "b"}, false)
	f.multi, f.state.selection, f.state.selectionIdx = true, map[ID]int{}, 1
	f.toggleLocked(0)
	f.toggleLocked(1)
	id := f.state.ids[0]
	f.applyDelta(delta{updated: []entry{{id: id, text: "a", flags: Unselectable}}})
	ids, ok := f.confirmSelection()
	assert.That(t, ok, "confirmed")
	assert.EqualArrays(t, ids, []ID{f.state.ids[1]})
}
