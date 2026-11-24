package commands

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/src/litescreen"
)

// The test frame is followCols wide and shows followBodyRows body rows: the
// screen is one row taller, for the header.
const (
	followCols     = 40
	followBodyRows = 10
)

// newTestFollowFrame returns a frame on a headless screen, plus everything
// the screen writes out.
func newTestFollowFrame(t *testing.T) (*followFrame, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	scr, err := litescreen.NewWithOptions(litescreen.Options{
		Out:  &out,
		Size: func() (int, int) { return followCols, followBodyRows + 1 },
	})
	require.NoError(t, err)
	require.NoError(t, scr.Init())
	t.Cleanup(scr.Fini)
	return newFollowFrame(scr), &out
}

func numberedLines(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i)
	}
	return lines
}

// draw runs one redraw the way the follow loops do.
func (f *followFrame) draw(lines []string, off *int, tail *bool, err error) {
	f.Begin()
	f.Header(2, "interval", "q exit")
	f.Body(lines, off, tail, err)
	f.End()
}

func TestFollowFrame_BodyScrollState(t *testing.T) {
	const bottom = 30 - followBodyRows // max offset for 30 lines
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
			f, _ := newTestFollowFrame(t)
			off, tail := tc.off, tc.tail
			f.draw(numberedLines(tc.lines), &off, &tail, nil)
			assert.Equal(t, off, tc.wantOff)
			assert.Equal(t, tail, tc.wantTail)
		})
	}
}

// Scrolling down to the bottom by hand re-arms tail, so rows that arrive
// afterwards stay in view. Scrolling anywhere short of it does not.
func TestFollowFrame_BodyTailResume(t *testing.T) {
	for name, tc := range map[string]struct {
		scrollTo int
		wantOff  int
		wantTail bool
	}{
		"at the old bottom":    {30 - followBodyRows, 40 - followBodyRows, true},
		"short of the bottom":  {30 - followBodyRows - 1, 30 - followBodyRows - 1, false},
		"g at the top is kept": {0, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := newTestFollowFrame(t)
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
func TestFollowFrame_BodyErrorKeepsScrollState(t *testing.T) {
	const bottom = 30 - followBodyRows
	f, _ := newTestFollowFrame(t)
	off, tail := bottom, false
	f.draw(numberedLines(30), &off, &tail, nil)

	f.draw(numberedLines(30), &off, &tail, errors.New("boom"))
	assert.Equal(t, off, bottom)
	assert.That(t, !tail, "tail untouched by the error")

	f.draw(numberedLines(40), &off, &tail, nil)
	assert.Equal(t, off, 40-followBodyRows)
	assert.That(t, tail, "tail re-armed from the bottom remembered across the error")
}

// The '>' on the header row says a visible line runs past the right edge. Its
// cell is otherwise blank, so it shows up in the output only when painted.
func TestFollowFrame_TruncationIndicator(t *testing.T) {
	fits := strings.Repeat("x", followCols)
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
		"a clipped line below the visible rows": {append(numberedLines(followBodyRows), clipped), false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f, out := newTestFollowFrame(t)
			out.Reset()
			off, tail := 0, false
			f.draw(tc.lines, &off, &tail, nil)
			assert.Equal(t, strings.Contains(out.String(), ">"), tc.want, "screen output: %q", out.String())
		})
	}
}

// The follow view opens on the newest commits in both orders: the last rows
// by default, the first rows under --reverse -- and a reversed view stays on
// them as history grows, with nothing re-arming tail behind its back.
func TestTreeCommand_FollowOpensOnNewest(t *testing.T) {
	for name, tc := range map[string]struct {
		reverse   bool
		wantFirst int // index of the first visible line
	}{
		"oldest-first: newest are the last rows": {false, 30 - followBodyRows},
		"reverse: newest are the first rows":     {true, 0},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := &TreeCommand{Reverse: tc.reverse}
			f, _ := newTestFollowFrame(t)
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
