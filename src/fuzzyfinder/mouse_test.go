package fuzzyfinder_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	ff "github.com/lczyk/gitgum/src/fuzzyfinder"
)

func (s *frameScreen) EnablePaste() { s.paste = true }

func (s *frameScreen) EnableMouse(flags ...tcell.MouseFlags) { s.mouse = flags }

func (s *frameScreen) mouseEvent(row int, b tcell.ButtonMask) {
	s.events <- tcell.NewEventMouse(5, row, b, tcell.ModNone)
}

func (s *frameScreen) click(row int, b tcell.ButtonMask) {
	s.mouseEvent(row, b)
	s.mouseEvent(row, tcell.ButtonNone)
}

// row returns what the last frame shows on a row, without trailing blanks or
// the scrollbar.
func (s *frameScreen) row(y int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := strings.Split(s.frame, "\n")
	if y >= len(rows) {
		return ""
	}
	return strings.TrimRight(strings.ReplaceAll(rows[y], "\x00", " "), " \u2502\u2588")
}

func (s *frameScreen) showsRow(t *testing.T, y int, want string) {
	t.Helper()
	eventually(t, func() bool { return s.row(y) == want }, fmt.Sprintf("row %d should show %q", y, want))
}

func items(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("item %d", i)
	}
	return out
}

func stillOpen(t *testing.T, done <-chan findResult) {
	t.Helper()
	select {
	case r := <-done:
		t.Fatalf("the picker closed with %v", r.res.Items)
	case <-time.After(30 * time.Millisecond):
	}
}

func TestMouse_ClickMovesThenPicks(t *testing.T) {
	t.Parallel()
	scr := newFrameScreen(t)
	done := startFind(ff.NewFeedFrom(items(4)), ff.Opt{Screen: scr, Mouse: true})
	scr.showsRow(t, 8, "> item 0") // the prompt is on row 9

	scr.click(6, tcell.Button1)
	scr.showsRow(t, 6, "> item 2")
	stillOpen(t, done)

	scr.click(6, tcell.Button1)
	r := <-done
	require.NoError(t, r.err)
	assert.EqualArrays(t, r.res.Items, []string{"item 2"})
}

func TestMouse_ReleaseElsewhereDoesNotPick(t *testing.T) {
	t.Parallel()
	scr := newFrameScreen(t)
	done := startFind(ff.NewFeedFrom(items(4)), ff.Opt{Screen: scr, Mouse: true})
	scr.showsRow(t, 8, "> item 0")

	scr.mouseEvent(8, tcell.Button1)
	scr.mouseEvent(3, tcell.ButtonNone)
	stillOpen(t, done)
	scr.click(9, tcell.Button1) // the prompt
	scr.click(1, tcell.Button1) // past the last item
	stillOpen(t, done)
	scr.press(tcell.KeyEsc)
	assert.Error(t, (<-done).err, ff.ErrAbort)
}

func TestMouse_WheelStopsAtTheEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name               string
		reverse            bool
		first, last        int // rows of the first and last item
		towardLast, toward tcell.ButtonMask
	}{
		{"bottom up", false, 8, 6, tcell.WheelUp, tcell.WheelDown},
		{"reverse", true, 1, 3, tcell.WheelDown, tcell.WheelUp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scr := newFrameScreen(t)
			done := startFind(ff.NewFeedFrom(items(3)), ff.Opt{Screen: scr, Mouse: true, Reverse: tc.reverse})
			scr.showsRow(t, tc.first, "> item 0")
			scr.mouseEvent(0, tc.toward)
			scr.mouseEvent(0, tc.towardLast)
			scr.showsRow(t, (tc.first+tc.last)/2, "> item 1")
			for range 5 {
				scr.mouseEvent(0, tc.towardLast)
			}
			scr.showsRow(t, tc.last, "> item 2")
			scr.press(tcell.KeyEnter)
			assert.EqualArrays(t, (<-done).res.Items, []string{"item 2"})
		})
	}
}

func TestMouse_SecondPageUnderAHeader(t *testing.T) {
	t.Parallel()
	scr := newFrameScreen(t)
	done := startFind(ff.NewFeedFrom(items(20)), ff.Opt{Screen: scr, Mouse: true, Header: "pick"})
	scr.showsRow(t, 7, "> item 0")
	scr.press(tcell.KeyPgUp)
	scr.showsRow(t, 7, "> item 8")

	scr.click(8, tcell.Button1) // the header
	scr.click(5, tcell.Button1)
	scr.showsRow(t, 5, "> item 10")
	scr.click(5, tcell.Button1)
	assert.EqualArrays(t, (<-done).res.Items, []string{"item 10"})
}

func TestMouse_RightClickToggles(t *testing.T) {
	t.Parallel()
	scr := newFrameScreen(t)
	done := startFind(ff.NewFeedFrom(items(4)), ff.Opt{Screen: scr, Mouse: true, Multi: true})
	scr.showsRow(t, 8, "> item 0")
	scr.click(6, tcell.Button2)
	scr.showsRow(t, 6, ">>item 2")
	scr.click(5, tcell.Button2)
	scr.showsRow(t, 5, ">>item 3")
	scr.click(6, tcell.Button2)
	scr.showsRow(t, 6, "> item 2")
	scr.press(tcell.KeyEnter)
	assert.EqualArrays(t, (<-done).res.Items, []string{"item 3"})
}

func TestMouse_UnselectableItemIsNotPicked(t *testing.T) {
	t.Parallel()
	scr := newFrameScreen(t)
	feed := ff.NewFeed()
	feed.Add("one")
	feed.AddWith("look only", ff.Unselectable)
	feed.Close()
	done := startFind(feed, ff.Opt{Screen: scr, Mouse: true})
	scr.showsRow(t, 8, "> one")
	scr.click(7, tcell.Button1)
	scr.click(7, tcell.Button1)
	scr.showsRow(t, 7, "> look only")
	stillOpen(t, done)
	scr.press(tcell.KeyEsc)
	assert.Error(t, (<-done).err, ff.ErrAbort)
}

func TestMouse_OffByDefault(t *testing.T) {
	t.Parallel()
	scr := newFrameScreen(t)
	done := startFind(ff.NewFeedFrom(items(4)), ff.Opt{Screen: scr})
	scr.showsRow(t, 8, "> item 0")
	scr.click(8, tcell.Button1)
	scr.mouseEvent(0, tcell.WheelUp)
	stillOpen(t, done)
	assert.Equal(t, scr.row(8), "> item 0")
	assert.Equal(t, len(scr.mouse), 0)
	scr.press(tcell.KeyEsc)
	<-done
}

func TestPaste_IsToldFromTyping(t *testing.T) {
	t.Parallel()
	scr := newFrameScreen(t)
	done := startFind(ff.NewFeedFrom(items(1)), ff.Opt{Screen: scr})
	scr.press(tcell.KeyEsc)
	<-done
	assert.That(t, scr.paste, "bracketed paste is on")
}

func TestMouse_AsksForButtonsOnly(t *testing.T) {
	t.Parallel()
	scr := newFrameScreen(t)
	done := startFind(ff.NewFeedFrom(items(1)), ff.Opt{Screen: scr, Mouse: true})
	scr.press(tcell.KeyEsc)
	<-done
	assert.EqualArrays(t, scr.mouse, []tcell.MouseFlags{tcell.MouseButtonEvents})
}
