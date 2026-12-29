package fuzzyfinder

import (
	"context"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
)

const (
	acuteE    = "e\u0301"
	astronaut = "\U0001F469\u200d\U0001F680"
	ukFlag    = "\U0001F1EC\U0001F1E7"
)

type gridScreen struct {
	initFailScreen
	w, h   int
	cells  map[[2]int]string
	styles map[[2]int]tcell.Style
	cx, cy int
}

func (s *gridScreen) Size() (int, int) { return s.w, s.h }
func (s *gridScreen) Clear() {
	s.cells = map[[2]int]string{}
	s.styles = map[[2]int]tcell.Style{}
}
func (s *gridScreen) SetContent(x, y int, r rune, rest []rune, st tcell.Style) {
	s.cells[[2]int{x, y}] = string(r) + string(rest)
	s.styles[[2]int{x, y}] = st
}
func (s *gridScreen) ShowCursor(x, y int) { s.cx, s.cy = x, y }

func newGridFinder(t *testing.T, opt Opt, items ...string) (*finder, *gridScreen) {
	t.Helper()
	scr := &gridScreen{w: 40, h: 5}
	scr.Clear()
	f := newDeltaFinder(t, items, false)
	opt = opt.withDefaults()
	f.opt, f.term = &opt, scr
	return f, scr
}

func TestDraw_ClustersTakeOneCell(t *testing.T) {
	item := acuteE + astronaut + "x" + ukFlag + "y"
	f, scr := newGridFinder(t, Opt{Prompt: ukFlag + ">", Header: astronaut + "h"}, item)
	f._draw()

	prompt := map[int]string{}
	for at, text := range scr.cells {
		if at[1] == 4 {
			prompt[at[0]] = text
		}
	}
	// "1/1  page 1/1" and a gap of two come first
	assert.Equal(t, prompt[15], ukFlag)
	assert.Equal(t, prompt[17], ">")
	assert.Equal(t, scr.cx, 18)

	assert.Equal(t, scr.cells[[2]int{2, 3}], astronaut)
	assert.Equal(t, scr.cells[[2]int{4, 3}], "h")

	for x, want := range map[int]string{2: acuteE, 3: astronaut, 5: "x", 6: ukFlag, 8: "y"} {
		assert.Equal(t, scr.cells[[2]int{x, 2}], want, "column %d", x)
	}
}

// A match on any rune of a cluster lights up the cluster.
func TestDraw_HighlightCoversTheCluster(t *testing.T) {
	f, scr := newGridFinder(t, Opt{}, "aa", "x"+acuteE+"y")
	f.state.input = []rune("\u0301")
	f.filter()
	f._draw()
	hit, _, _ := scr.styles[[2]int{3, 3}].Decompose()
	miss, _, _ := scr.styles[[2]int{4, 3}].Decompose()
	assert.Equal(t, scr.cells[[2]int{3, 3}], acuteE)
	assert.That(t, hit != miss, "the match should stand out")
}

func TestDraw_LongItemIsCutBetweenClusters(t *testing.T) {
	f, scr := newGridFinder(t, Opt{}, astronaut+astronaut+astronaut+astronaut)
	scr.w = 10
	f._draw()
	for x, want := range map[int]string{2: astronaut, 4: astronaut, 6: astronaut, 8: "."} {
		assert.Equal(t, scr.cells[[2]int{x, 3}], want, "column %d", x)
	}
	assert.Equal(t, scr.cells[[2]int{9, 3}], ".")
}

func TestEdit_ByCluster(t *testing.T) {
	left, right := tcell.KeyLeft, tcell.KeyRight
	for _, tc := range []struct {
		name  string
		keys  []tcell.Key
		query string
		col   int // cursor, from the start of the query
	}{
		{"typed", nil, "a" + astronaut + acuteE, 4},
		{"backspace", []tcell.Key{tcell.KeyBackspace2}, "a" + astronaut, 3},
		{"backspace twice", []tcell.Key{tcell.KeyBackspace2, tcell.KeyBackspace2}, "a", 1},
		{"left", []tcell.Key{left}, "a" + astronaut + acuteE, 3},
		{"left twice", []tcell.Key{left, left}, "a" + astronaut + acuteE, 1},
		{"there and back", []tcell.Key{left, left, right}, "a" + astronaut + acuteE, 3},
		{"delete", []tcell.Key{tcell.KeyHome, right, tcell.KeyDelete}, "a" + acuteE, 1},
		{"backspace in the middle", []tcell.Key{left, tcell.KeyBackspace2}, "a" + acuteE, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, scr := newGridFinder(t, Opt{}, "item")
			events := make(chan tcell.Event, 1)
			f.termEventsChan = events
			for _, r := range "a" + astronaut + acuteE {
				events <- tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone)
				require.NoError(t, f.readKey(context.Background()))
			}
			for _, k := range tc.keys {
				events <- tcell.NewEventKey(k, 0, tcell.ModNone)
				require.NoError(t, f.readKey(context.Background()))
			}
			assert.Equal(t, string(f.state.input), tc.query)
			f._draw()
			start := 0
			for scr.cells[[2]int{start, 4}] != "a" || start < 13 {
				start++
			}
			assert.Equal(t, scr.cx-start, tc.col)
		})
	}
}

// Regression: inserting a rune that joined the cluster after the cursor left the
// cursor inside the new cluster, so the next key split it.
func TestEdit_JoinWithWhatFollows(t *testing.T) {
	for _, tc := range []struct {
		query string
		typed rune
		x     int
	}{
		{"\u0301b", 'e', 2},
		{ukFlag, '\U0001F1FA', 2},
		{"ab", 'c', 1},
	} {
		f, _ := newGridFinder(t, Opt{}, "item")
		f.state.input = []rune(tc.query)
		events := make(chan tcell.Event, 1)
		f.termEventsChan = events
		events <- tcell.NewEventKey(tcell.KeyRune, tc.typed, tcell.ModNone)
		require.NoError(t, f.readKey(context.Background()))
		assert.Equal(t, f.state.x, tc.x, "%q before %q", tc.typed, tc.query)
	}
}

// Regression: deleting what kept two characters apart left the cursor inside
// the one they became, and ctrl-w took the accent off a space.
func TestRegressionEdit_DeleteJoins(t *testing.T) {
	for _, tc := range []struct {
		query string
		at    int
		key   tcell.Key
		want  string
		x     int
	}{
		{"\U0001F1ECx\U0001F1E7", 1, tcell.KeyDelete, ukFlag, 2},
		{"\U0001F1ECx\U0001F1E7", 2, tcell.KeyBackspace2, ukFlag, 2},
		{"\U0001F1EC x\U0001F1E7", 3, tcell.KeyCtrlW, "\U0001F1EC \U0001F1E7", 2},
		{"a \u0301b", 4, tcell.KeyCtrlW, "a \u0301", 3},
	} {
		f, _ := newGridFinder(t, Opt{}, "item")
		f.state.input, f.state.x = []rune(tc.query), tc.at
		events := make(chan tcell.Event, 1)
		f.termEventsChan = events
		events <- tcell.NewEventKey(tc.key, 0, tcell.ModNone)
		require.NoError(t, f.readKey(context.Background()))
		assert.Equal(t, string(f.state.input), tc.want, "%q", tc.query)
		assert.Equal(t, f.state.x, tc.x, "%q", tc.query)
	}
}

// An emoji typed part by part can still be completed when the line is full.
func TestEdit_FullLineStillTakesAJoin(t *testing.T) {
	f, scr := newGridFinder(t, Opt{}, "item")
	scr.w = 5 // room for two columns
	events := make(chan tcell.Event, 1)
	f.termEventsChan = events
	for _, r := range astronaut + "x" {
		events <- tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone)
		require.NoError(t, f.readKey(context.Background()))
	}
	assert.Equal(t, string(f.state.input), astronaut)
}
