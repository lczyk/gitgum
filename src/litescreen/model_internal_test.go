package litescreen

// A property test for flushTo: random back buffers, flushed frame after
// frame into a small terminal model, must leave the model showing exactly
// what the back buffer says. The model implements only what flushTo emits
// (absolute cursor moves, SGR it ignores, text) plus the terminal behaviour the
// diff has to respect: overwriting either half of a double-width character
// blanks both halves, and not every terminal draws a cluster of several runes
// as one character. On a terminal that draws them rune by rune, only the cells
// outside such clusters have to match.

import (
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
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
	cx, cy int
}

func newVT(w, h int, joins bool) *vt {
	v := &vt{w: w, h: h, joins: joins, cells: make([][]string, h)}
	for y := range v.cells {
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
		if out[i] == 0x1b {
			require.That(t, i+1 < len(out) && out[i+1] == '[', "bare ESC at %d in %q", i, out)
			j := i + 2
			for j < len(out) && (out[j] < 0x40 || out[j] > 0x7e) {
				j++
			}
			require.That(t, j < len(out), "unterminated CSI in %q", out)
			params, final := string(out[i+2:j]), out[j]
			switch final {
			case 'H':
				row, col, ok := strings.Cut(params, ";")
				require.That(t, ok, "CUP without column: %q", params)
				r, err := strconv.Atoi(row)
				require.NoError(t, err)
				c, err := strconv.Atoi(col)
				require.NoError(t, err)
				require.That(t, r >= 1 && r <= v.h && c >= 1 && c <= v.w, "CUP %d;%d off a %dx%d screen", r, c, v.w, v.h)
				v.cy, v.cx = r-1, c-1
			case 'm', 'h', 'l':
				// SGR and private modes do not move cells.
			default:
				t.Fatalf("unexpected CSI final %q in %q", final, out)
			}
			i = j + 1
			continue
		}
		text, _, _ := strings.Cut(string(out[i:]), "\x1b")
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
	f.set(0, 0, liteCell{mainc: '\u2764', combc: []rune{'\ufe0f'}})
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
		v.cx = min(v.cx+2, v.w-1)
		return
	}
	row[v.cx] = s
	v.cx = min(v.cx+1, v.w-1)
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

// expectedRow renders a back-buffer row the way flushTo promises to: controls
// and zero-width cells blank, a wide character in the last column blank, a wide
// one elsewhere followed by its phantom (whatever the caller put there).
func expectedRow(fb *framebuf, y int) []string {
	row := make([]string, fb.width)
	for x := 0; x < fb.width; x++ {
		c := fb.back[y][x]
		w := grapheme.CellWidth(c.mainc, c.combc)
		switch {
		case w == 0 || w == 2 && x == fb.width-1:
			row[x] = " "
		case w == 2:
			row[x], row[x+1] = string(c.mainc)+string(c.combc), phantom
			x++
		default:
			row[x] = string(c.mainc) + string(c.combc)
		}
	}
	return row
}

func TestFramebuf_FlushMatchesTerminalModel(t *testing.T) {
	const w, h, frames = 12, 3, 3000
	alphabet := []string{
		" ", " ", "a", "b", "\u65e5", "\u3042", "\x1b", "\x00", "\t", "\u0301", "\u200b",
		"e\u0301", "\u2764\ufe0f", "\U0001F469\u200d\U0001F680", "\U0001F44D\U0001F3FD",
		"\u2764\ufe0f\u200d\U0001F525", "\U0001F1EC\U0001F1E7", "\U0001F468\u200d\U0001F469\u200d\U0001F467",
	}
	for _, joins := range []bool{true, false} {
		t.Run(map[bool]string{true: "joins clusters", false: "draws them apart"}[joins], func(t *testing.T) {
			rng := rand.New(rand.NewPCG(7, 11))
			fb := newFramebuf(w, h)
			term := newVT(w, h, joins)
			for frame := range frames {
				if rng.IntN(3) == 0 {
					fb.clear()
				}
				for range rng.IntN(2 * w) {
					mainc, combc := grapheme.Split(alphabet[rng.IntN(len(alphabet))])
					fb.set(rng.IntN(w), rng.IntN(h), liteCell{mainc: mainc, combc: combc})
				}
				if rng.IntN(10) == 0 {
					fb.invalidate()
				}
				term.apply(t, fb.flush(0, rng.IntN(w), rng.IntN(h), rng.IntN(2) == 0))
				for y := range h {
					want, got := expectedRow(fb, y), slices.Clone(term.cells[y])
					if !joins {
						blankJoined(want, got)
					}
					assert.That(t, slices.Equal(got, want), "frame %d row %d: model %q vs back %q", frame, y, got, want)
				}
				if t.Failed() {
					return
				}
			}
		})
	}
}

// blankJoined clears the cells of every cluster of several runes from both
// rows. A terminal that draws them apart can't show those right, but nothing
// else may be off.
func blankJoined(want, got []string) {
	for x, s := range want {
		if utf8.RuneCountInString(s) == 1 || s == phantom {
			continue
		}
		want[x], got[x] = "", ""
		if x+1 < len(want) && want[x+1] == phantom {
			want[x+1], got[x+1] = "", ""
		}
	}
}
