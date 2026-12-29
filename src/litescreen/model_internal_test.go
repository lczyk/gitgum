package litescreen

// A property test for flushTo: random back buffers, flushed frame after
// frame into a small terminal model, must leave the model showing exactly
// what the back buffer says. The model implements the sequences a Screen sends,
// for these frames and for the whole sessions in session_internal_test.go, and
// fails on any other. It has the terminal behaviour the diff has to respect:
// overwriting either half of a double-width character
// blanks both halves, and not every terminal draws a cluster of several runes
// as one character. On a terminal that draws them rune by rune, only the cells
// outside such clusters have to match.

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/src/litescreen/ansi"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
	"github.com/mattn/go-runewidth"
)

// phantom marks the right half of a wide character in the model and in the
// expected grid.
const phantom = "phantom"

type vt struct {
	w, h   int
	joins  bool // draws a cluster as one character, rather than rune by rune
	cells  [][]string
	styles [][]tcell.Style
	cx, cy int
	sgr    string // every SGR since the last reset
	style  tcell.Style

	// For whole sessions, see session.
	scrolled []string
	behind   *vt // the main screen while the alternate one shows
	modes    map[string]bool
	shape    string // of the cursor
}

func (v *vt) resize(w, h int) {
	old := *v
	next := newVT(w, h, v.joins)
	v.w, v.h, v.cells, v.styles = w, h, next.cells, next.styles
	for y := range min(h, old.h) {
		copy(v.cells[y], old.cells[y])
		if w < old.w && old.cells[y][w] == phantom {
			v.cells[y][w-1] = " "
		}
	}
	v.cx, v.cy = min(v.cx, w-1), min(v.cy, h-1)
	if v.behind != nil {
		v.behind.resize(w, h)
	}
}

// main returns the lines of the main screen.
func (v *vt) main() []string {
	if v.behind != nil {
		v = v.behind
	}
	lines := make([]string, v.h)
	for y := range lines {
		lines[y] = v.text(y)
	}
	return lines
}

func (v *vt) lineFeed() {
	if v.cy+1 < v.h {
		v.cy++
		return
	}
	v.scrolled = append(v.scrolled, v.text(0))
	blank := newVT(v.w, 1, v.joins)
	v.cells = append(v.cells[1:], blank.cells[0])
	v.styles = append(v.styles[1:], blank.styles[0])
}

func (v *vt) setMode(t *testing.T, mode string, on bool) {
	t.Helper()
	if v.modes == nil {
		return
	}
	name, ok := strings.CutPrefix(mode, "?")
	require.That(t, ok, "not a private mode: %q", mode)
	if name == "1049" && on != v.modes[name] {
		if on {
			main := *v
			v.behind = &main
			alt := newVT(v.w, v.h, v.joins)
			v.cells, v.styles = alt.cells, alt.styles
		} else {
			v.cells, v.styles, v.cx, v.cy = v.behind.cells, v.behind.styles, v.behind.cx, v.behind.cy
			v.behind = nil
		}
	}
	v.modes[name] = on
}

func (f *framebuf) flush(yOrigin, cx, cy int, cursorVisible bool) []byte {
	return f.flushTo(nil, yOrigin, cx, cy, cursorVisible)
}

func newVT(w, h int, joins bool) *vt {
	v := &vt{w: w, h: h, joins: joins, cells: make([][]string, h), styles: make([][]tcell.Style, h)}
	for y := range v.cells {
		v.styles[y] = make([]tcell.Style, w)
		v.cells[y] = make([]string, w)
		for x := range v.cells[y] {
			v.cells[y][x] = " "
		}
	}
	return v
}

// apply feeds one flushed frame through the model.
func (v *vt) apply(t *testing.T, out []byte) {
	t.Helper()
	for i := 0; i < len(out); {
		if v.modes != nil && strings.HasPrefix(string(out[i:]), "\x1b]52;c;") {
			end := strings.Index(string(out[i:]), "\x1b\\")
			require.That(t, end > 0, "unterminated OSC in %q", out)
			i += end + 2
			continue
		}
		if c := out[i]; c == '\n' || c == '\r' {
			require.That(t, v.modes != nil, "control %q drawn in %q", c, out)
			if c == '\r' {
				v.cx = 0
			} else {
				v.lineFeed()
			}
			i++
			continue
		}
		if out[i] == 0x1b {
			require.That(t, i+1 < len(out) && out[i+1] == '[', "bare ESC at %d in %q", i, out)
			j := i + 2
			for j < len(out) && (out[j] < 0x40 || out[j] > 0x7e) {
				j++
			}
			require.That(t, j < len(out), "unterminated CSI in %q", out)
			params, final := string(out[i+2:j]), out[j]
			switch final {
			case 'J':
				from := v.cy
				if params == "2" {
					from = 0
				} else {
					require.Equal(t, v.cx, 0, "the model only erases whole lines")
				}
				blank := newVT(v.w, v.h, v.joins)
				for y := from; y < v.h; y++ {
					v.cells[y], v.styles[y] = blank.cells[y], blank.styles[y]
				}
			case 'q':
				v.shape = strings.TrimSuffix(params, " ")
			case 'H':
				if params == "" {
					v.cx, v.cy = 0, 0
					break
				}
				row, col, ok := strings.Cut(params, ";")
				require.That(t, ok, "CUP without column: %q", params)
				r, err := strconv.Atoi(row)
				require.NoError(t, err)
				c, err := strconv.Atoi(col)
				require.NoError(t, err)
				require.That(t, r >= 1 && r <= v.h && c >= 1 && c <= v.w, "CUP %d;%d off a %dx%d screen", r, c, v.w, v.h)
				v.cy, v.cx = r-1, c-1
			case 'C':
				n := 1
				if params != "" {
					var err error
					n, err = strconv.Atoi(params)
					require.NoError(t, err)
				}
				require.That(t, v.cx+n < v.w, "CUF %d from column %d off a screen %d wide", n, v.cx, v.w)
				v.cx += n
			case 'K':
				require.Equal(t, params, "")
				v.erase(v.cells[v.cy], v.cx)
				for x := v.cx; x < v.w; x++ {
					v.cells[v.cy][x], v.styles[v.cy][x] = " ", v.style
				}
			case 'm':
				if params == "" || strings.HasPrefix(params, "0;") {
					v.sgr = ""
				}
				v.sgr += string(out[i : j+1])
				v.style = ansi.Parse(v.sgr+"x", tcell.StyleDefault)[0].Style
			case 'h', 'l':
				v.setMode(t, params, final == 'h')
			default:
				t.Fatalf("unexpected CSI final %q in %q", final, out)
			}
			i = j + 1
			continue
		}
		text := string(out[i:])
		if end := strings.IndexAny(text, "\x1b\r\n"); end >= 0 {
			text = text[:end]
		}
		require.That(t, utf8.ValidString(text), "bad utf-8 at %d in %q", i, out)
		i += len(text)
		if v.joins {
			for cluster, w := range grapheme.All(text) {
				v.put(t, cluster, w)
			}
			continue
		}
		for _, r := range text {
			w := runewidth.RuneWidth(r)
			if r == '\ufe0f' {
				w = 1 // widens the narrow character before it
			}
			if w > 0 {
				v.put(t, string(r), w)
			}
		}
	}
}

// A terminal that draws a cluster in one column must not show what was in the
// second one before.
func TestFramebuf_BlanksBeforeAWideCluster(t *testing.T) {
	f := &framebuf{}
	f.resize(4, 1)
	f.set(0, 0, '\u2764', []rune{'\ufe0f'}, tcell.StyleDefault)
	out := string(f.flush(0, -1, -1, false))
	assert.ContainsString(t, out, "\x1b[1;1H\x1b[m  \x1b[1;1H\u2764\ufe0f")
}

// put writes a character at the cursor with auto-wrap off: the cursor never
// leaves the last column.
func (v *vt) put(t *testing.T, s string, w int) {
	t.Helper()
	require.That(t, w == 1 || w == 2, "model only handles 1 and 2 columns, got %q", s)
	row := v.cells[v.cy]
	v.erase(row, v.cx)
	if w == 2 {
		if v.cx+1 == v.w {
			// Only a later rune of a cluster can end up in the last column, on
			// a terminal that doesn't join them.
			require.That(t, !v.joins, "wide character emitted in the last column")
			return
		}
		v.erase(row, v.cx+1)
		row[v.cx], row[v.cx+1] = s, phantom
		v.styles[v.cy][v.cx], v.styles[v.cy][v.cx+1] = v.style, v.style
		v.cx = min(v.cx+2, v.w-1)
		return
	}
	row[v.cx] = s
	v.styles[v.cy][v.cx] = v.style
	v.cx = min(v.cx+1, v.w-1)
}

// dirty fills the screen with something no test draws.
func (v *vt) dirty() *vt {
	for _, row := range v.cells {
		for x := range row {
			row[x] = "#"
		}
	}
	return v
}

// text is what a row shows, without the blank end.
func (v *vt) text(y int) string {
	var b strings.Builder
	for _, s := range v.cells[y] {
		if s != phantom {
			b.WriteString(s)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// erase blanks the cell at x and, if it is half of a wide character, the
// other half.
func (v *vt) erase(row []string, x int) {
	switch {
	case row[x] == phantom:
		row[x-1], row[x] = " ", " "
	case x+1 < len(row) && row[x+1] == phantom:
		row[x], row[x+1] = " ", " "
	default:
		row[x] = " "
	}
}

// expectedRow renders a back-buffer row the way flushTo promises to: a wide
// character is followed by its phantom, whatever the caller put there.
func expectedRow(fb *framebuf, y int) []string {
	row := make([]string, fb.width)
	for x := 0; x < fb.width; x++ {
		c := fb.back[y][x]
		s := string(c.mainc)
		if c.cluster != 0 {
			s = fb.clusters[c.cluster].text
		}
		if fg, bg, attrs := c.style().Decompose(); true {
			s = fmt.Sprint(s, " ", fg, bg, attrs)
		}
		row[x] = s
		if c.width == 2 {
			row[x+1] = phantom
			x++
		}
	}
	return row
}

func (v *vt) row(y int) []string {
	row := slices.Clone(v.cells[y])
	for x := range row {
		if row[x] != phantom {
			fg, bg, attrs := v.styles[y][x].Decompose()
			row[x] = fmt.Sprint(row[x], " ", fg, bg, attrs)
		}
	}
	return row
}

var modelStyles = []tcell.Style{
	tcell.StyleDefault,
	tcell.StyleDefault,
	tcell.StyleDefault.Bold(true),
	tcell.StyleDefault.Foreground(tcell.ColorRed),
	tcell.StyleDefault.Background(tcell.Color200).Reverse(true),
	tcell.StyleDefault.Foreground(tcell.NewRGBColor(1, 2, 3)).Italic(true),
}

var modelAlphabet = []string{
	" ", " ", "a", "b", "\u65e5", "\u3042", "\x1b", "\x00", "\t", "\u0301", "\u200b",
	"e\u0301", "\u2764\ufe0f", "\U0001F469\u200d\U0001F680", "\U0001F44D\U0001F3FD",
	"\u2764\ufe0f\u200d\U0001F525", "\U0001F1EC\U0001F1E7", "\U0001F468\u200d\U0001F469\u200d\U0001F467",
}

// checkAgainstModel draws what pick chooses for a number of frames and compares
// a terminal with the back buffer after each. pick(n) returns 0 <= i < n.
func checkAgainstModel(t *testing.T, w, h, frames int, joins bool, pick func(n int) int) {
	t.Helper()
	fb := newFramebuf(w, h)
	fb.maxClusters = 4 // so that unused ones are dropped now and then
	term := newVT(w, h, joins).dirty()
	for frame := range frames {
		if pick(3) == 0 {
			fb.clear()
		}
		for range pick(2 * w) {
			mainc, combc := grapheme.Split(modelAlphabet[pick(len(modelAlphabet))])
			fb.set(pick(w), pick(h), mainc, combc, modelStyles[pick(len(modelStyles))])
			fb.maxClusters = min(fb.maxClusters, len(fb.clusters)+4)
		}
		if pick(10) == 1 {
			fb.invalidate()
		}
		cx, cy, shown := pick(w), pick(h), pick(2) == 0
		term.apply(t, fb.flush(0, cx, cy, shown))
		if shown {
			assert.Equal(t, [2]int{term.cx, term.cy}, [2]int{cx, cy}, "cursor in frame %d", frame)
		}
		assert.Equal(t, string(fb.flush(0, cx, cy, shown)), "", "the same frame again is silent")
		for y := range h {
			want, got := expectedRow(fb, y), term.row(y)
			if !joins {
				blankJoined(fb, y, want, got)
			}
			assert.That(t, slices.Equal(got, want), "frame %d row %d: model %q vs back %q", frame, y, got, want)
		}
		if t.Failed() {
			return
		}
	}
}

func TestFramebuf_FlushMatchesTerminalModel(t *testing.T) {
	for _, joins := range []bool{true, false} {
		t.Run(map[bool]string{true: "joins clusters", false: "draws them apart"}[joins], func(t *testing.T) {
			rng := rand.New(rand.NewPCG(7, 11))
			checkAgainstModel(t, 12, 3, 3000, joins, rng.IntN)
		})
	}
}

func TestFramebuf_EveryTransition(t *testing.T) {
	const w = 4
	alphabet := []string{" ", "a", "\u65e5", "\U0001F469\u200d\U0001F680"}
	total := 1
	for range w {
		total *= len(alphabet)
	}
	put := func(fb *framebuf, row int) {
		for x := range w {
			mainc, combc := grapheme.Split(alphabet[row%len(alphabet)])
			fb.set(x, 0, mainc, combc, tcell.StyleDefault)
			row /= len(alphabet)
		}
	}
	for from := range total {
		for to := from % 3; to < total; to += 3 { // a third, to keep it quick
			fb, term := newFramebuf(w, 1), newVT(w, 1, true)
			put(fb, from)
			term.apply(t, fb.flush(0, 0, 0, false))
			put(fb, to)
			term.apply(t, fb.flush(0, 0, 0, false))
			if got, want := term.row(0), expectedRow(fb, 0); !slices.Equal(got, want) {
				t.Fatalf("%d to %d: model %q vs back %q", from, to, got, want)
			}
		}
	}
}

func FuzzFramebuf(f *testing.F) {
	f.Add(uint8(12), uint8(3), true, []byte("0123456789abcdef0123456789abcdef"))
	f.Add(uint8(1), uint8(1), false, []byte{1, 2, 4, 0, 0, 1, 12, 0, 0, 2})
	f.Fuzz(func(t *testing.T, w, h uint8, joins bool, picks []byte) {
		checkAgainstModel(t, 1+int(w%20), 1+int(h%4), 1+len(picks)/16, joins, picker(picks))
	})
}

// picker chooses by the bytes of a fuzz input, and 0 when there are none left.
func picker(picks []byte) func(n int) int {
	return func(n int) int {
		if len(picks) == 0 {
			return 0
		}
		p := int(picks[0]) % n
		picks = picks[1:]
		return p
	}
}

// blankJoined clears the cells of every cluster of several runes from both
// rows. A terminal that draws them apart can't show those right, but nothing
// else may be off.
func blankJoined(fb *framebuf, y int, want, got []string) {
	for x, s := range want {
		if s == phantom || fb.back[y][x].cluster == 0 {
			continue
		}
		want[x], got[x] = "", ""
		if x+1 < len(want) && want[x+1] == phantom {
			want[x+1], got[x+1] = "", ""
		}
	}
}
