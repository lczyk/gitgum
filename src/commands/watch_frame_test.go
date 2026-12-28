package commands

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/src/litescreen"
	"github.com/lczyk/gitgum/src/litescreen/ansi"
)

func TestWatchInterval(t *testing.T) {
	cases := map[string]time.Duration{
		"2":      2 * time.Second,
		"2.5":    2500 * time.Millisecond,
		"3s":     3 * time.Second,
		"1m":     time.Minute,
		"1500ms": 1500 * time.Millisecond,
		"1":      time.Second,
		// under the floor: raised to it, whichever way it is spelled
		"0.2":   time.Second,
		"250ms": time.Second,
		"0":     time.Second,
		"-3":    time.Second,
	}
	for in, want := range cases {
		t.Run(in, func(t *testing.T) {
			var w watchInterval
			require.NoError(t, w.UnmarshalFlag(in))
			assert.Equal(t, time.Duration(w), want)
		})
	}
	for _, in := range []string{"", "junk", "3x", "nan", "inf", "s"} {
		t.Run("rejects "+in, func(t *testing.T) {
			w := watchInterval(7 * time.Second)
			assert.That(t, w.UnmarshalFlag(in) != nil, "%q should not parse", in)
			assert.Equal(t, w, watchInterval(7*time.Second), "a rejected value must not be stored")
		})
	}
}

// The test frame is watchCols wide and shows watchBodyRows body rows: the
// screen is one row taller, for the header.
const (
	watchCols     = 40
	watchBodyRows = 10
)

// newTestWatchFrame returns a frame on a headless screen, plus everything
// the screen writes out.
func newTestWatchFrame(t *testing.T) (*watchFrame, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	scr, err := litescreen.NewWithOptions(litescreen.Options{
		Out:  &out,
		Size: func() (int, int) { return watchCols, watchBodyRows + 1 },
	})
	require.NoError(t, err)
	require.NoError(t, scr.Init())
	t.Cleanup(scr.Fini)
	return newWatchFrame(scr), &out
}

func numberedLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i)
	}
	return lines
}

// draw runs one redraw the way the watch loops do.
func (f *watchFrame) draw(lines []string, off *int, tail *bool, err error) {
	f.Begin()
	f.Header(watchInterval(2*time.Second), "interval", "q exit")
	f.Body(lines, off, tail, err)
	f.End()
}

func TestWatchFrame_BodyScrollState(t *testing.T) {
	const bottom = 30 - watchBodyRows // max offset for 30 lines
	cases := map[string]struct {
		lines    int
		off      int
		tail     bool
		wantOff  int
		wantTail bool
	}{
		"tail pins the view to the last rows":   {30, 0, true, bottom, true},
		"no tail leaves the offset alone":       {30, 7, false, 7, false},
		"an offset above the top is clamped":    {30, -5, false, 0, false},
		"an offset past the end is clamped":     {30, 99, false, bottom, false},
		"content that fits has nowhere to go":   {4, 3, false, 0, false},
		"tail with content that fits stays put": {4, 0, true, 0, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, _ := newTestWatchFrame(t)
			off, tail := tc.off, tc.tail
			f.draw(numberedLines(tc.lines), &off, &tail, nil)
			assert.Equal(t, off, tc.wantOff)
			assert.Equal(t, tail, tc.wantTail)
		})
	}
}

// Scrolling down to the bottom by hand re-arms tail, so rows that arrive
// afterwards stay in view. Scrolling anywhere short of it does not.
func TestWatchFrame_BodyTailResume(t *testing.T) {
	for name, tc := range map[string]struct {
		scrollTo int
		wantOff  int
		wantTail bool
	}{
		"at the old bottom":    {30 - watchBodyRows, 40 - watchBodyRows, true},
		"short of the bottom":  {30 - watchBodyRows - 1, 30 - watchBodyRows - 1, false},
		"g at the top is kept": {0, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := newTestWatchFrame(t)
			off, tail := tc.scrollTo, false
			f.draw(numberedLines(30), &off, &tail, nil)
			require.Equal(t, off, tc.scrollTo)
			require.That(t, !tail, "the first draw has no earlier bottom to compare against")

			f.draw(numberedLines(40), &off, &tail, nil)
			assert.Equal(t, off, tc.wantOff)
			assert.Equal(t, tail, tc.wantTail)
		})
	}
}

// An error replaces the body for one redraw without disturbing the scroll
// state or what the frame remembers of the last bottom: a view parked there
// still picks tail back up when git recovers with more rows.
func TestWatchFrame_BodyErrorKeepsScrollState(t *testing.T) {
	const bottom = 30 - watchBodyRows
	f, _ := newTestWatchFrame(t)
	off, tail := bottom, false
	f.draw(numberedLines(30), &off, &tail, nil)

	f.draw(numberedLines(30), &off, &tail, errors.New("boom"))
	assert.Equal(t, off, bottom)
	assert.That(t, !tail, "tail untouched by the error")

	f.draw(numberedLines(40), &off, &tail, nil)
	assert.Equal(t, off, 40-watchBodyRows)
	assert.That(t, tail, "tail re-armed from the bottom remembered across the error")
}

// The '>' on the header row says a visible line runs past the right edge. Its
// cell is otherwise blank, so it shows up in the output only when painted.
func TestWatchFrame_TruncationIndicator(t *testing.T) {
	fits := strings.Repeat("x", watchCols)
	clipped := fits + "x"
	cases := map[string]struct {
		lines []string
		want  bool
	}{
		"every line fits":                        {numberedLines(5), false},
		"a line exactly as wide as the screen":   {[]string{"a", fits}, false},
		"a visible line one column too wide":     {[]string{"a", clipped}, true},
		"escapes do not count towards the width": {[]string{ansiRed + fits + ansiReset}, false},
		// 11 lines, 10 rows: the clipped one is the first row scrolled off.
		"a clipped line below the visible rows": {append(numberedLines(watchBodyRows), clipped), false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, out := newTestWatchFrame(t)
			out.Reset()
			off, tail := 0, false
			f.draw(tc.lines, &off, &tail, nil)
			assert.Equal(t, strings.Contains(out.String(), ">"), tc.want, "screen output: %q", out.String())
		})
	}
}

// The watch view opens on the newest commits in both orders: the last rows
// by default, the first rows under --reverse -- and a reversed view stays on
// them as history grows, with nothing re-arming tail behind its back.
func TestTreeCommand_WatchOpensOnNewest(t *testing.T) {
	for name, tc := range map[string]struct {
		reverse   bool
		wantFirst int // index of the first visible line
	}{
		"oldest-first: newest are the last rows": {false, 30 - watchBodyRows},
		"reverse: newest are the first rows":     {true, 0},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := &TreeCommand{Reverse: tc.reverse}
			f, _ := newTestWatchFrame(t)
			off, tail := 0, cmd.startsAtTail()
			f.draw(numberedLines(30), &off, &tail, nil)
			assert.Equal(t, off, tc.wantFirst)
			if tc.reverse {
				f.draw(numberedLines(40), &off, &tail, nil)
				assert.Equal(t, off, 0)
			}
		})
	}
}

// Wide runes count for two columns when deciding whether a line was clipped.
func TestWatchFrame_TruncIndicatorCountsWideRunes(t *testing.T) {
	cases := map[string]struct {
		line string
		want bool
	}{
		"exactly fits":     {strings.Repeat("\u65e5", watchCols/2), false},
		"one column over":  {strings.Repeat("\u65e5", watchCols/2) + "a", true},
		"narrow and wide":  {strings.Repeat("a", watchCols-1) + "\u65e5", true},
		"narrow just fits": {strings.Repeat("a", watchCols), false},
		"fits, with crlf":  {strings.Repeat("a", watchCols) + "\r", false},
		"over, with crlf":  {strings.Repeat("a", watchCols+1) + "\r", true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, out := newTestWatchFrame(t)
			off, tail := 0, false
			f.draw([]string{tc.line}, &off, &tail, nil)
			assert.Equal(t, strings.Contains(ansi.Strip(out.String()), ">"), tc.want)
		})
	}
}
