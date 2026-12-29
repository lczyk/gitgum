package grapheme_test

import (
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
)

const (
	acuteE    = "e\u0301"
	heart     = "\u2764\ufe0f"
	keycap    = "1\ufe0f\u20e3"
	astronaut = "\U0001F469\u200d\U0001F680"
	family    = "\U0001F468\u200d\U0001F469\u200d\U0001F467"
	thumbsUp  = "\U0001F44D\U0001F3FD"
	flag      = "\U0001F1EC\U0001F1E7"
	hangul    = "\u1100\u1161\u11a8"
)

func TestAll(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		clusters []string
		widths   []int
	}{
		{"empty", "", nil, nil},
		{"ascii", "ab", []string{"a", "b"}, []int{1, 1}},
		{"wide", "a\u4e16b", []string{"a", "\u4e16", "b"}, []int{1, 2, 1}},
		{"combining mark", acuteE + "x", []string{acuteE, "x"}, []int{1, 1}},
		{"emoji presentation", heart + "x", []string{heart, "x"}, []int{2, 1}},
		{"keycap", keycap, []string{keycap}, []int{2}},
		{"joined emoji", "a" + astronaut + family, []string{"a", astronaut, family}, []int{1, 2, 2}},
		{"skin tone", thumbsUp + thumbsUp, []string{thumbsUp, thumbsUp}, []int{2, 2}},
		{"flags pair up", flag + flag, []string{flag, flag}, []int{2, 2}},
		{"hangul jamo", hangul, []string{hangul}, []int{2}},
		{"controls stand alone", "\t\x1b\u0301", []string{"\t", "\x1b", "\u0301"}, []int{0, 0, 0}},
		{"line break", "a\r\nb", []string{"a", "\r\n", "b"}, []int{1, 0, 1}},
		{"mark on ascii after ascii", "ab\u0301", []string{"a", "b\u0301"}, []int{1, 1}},
		{"broken utf-8", "a\xff\u0301", []string{"a", "\xff\u0301"}, []int{1, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var clusters []string
			var widths []int
			sum := 0
			for c, w := range grapheme.All(tc.in) {
				clusters = append(clusters, c)
				widths = append(widths, w)
				sum += w
			}
			assert.EqualArrays(t, clusters, tc.clusters)
			assert.EqualArrays(t, widths, tc.widths)
			assert.Equal(t, grapheme.Width(tc.in), sum)
		})
	}
}

// Regression: ranging over the sequence used it up.
func TestRegressionAll_RangesTwice(t *testing.T) {
	seq := grapheme.All("abc")
	for range seq {
		break
	}
	n := 0
	for range seq {
		n++
	}
	assert.Equal(t, n, 3)
}

func TestAll_StopsWhenAsked(t *testing.T) {
	for _, s := range []string{"abc", flag + flag} {
		n := 0
		for range grapheme.All(s) {
			n++
			break
		}
		assert.Equal(t, n, 1)
	}
}

func TestCellWidth(t *testing.T) {
	assert.Equal(t, grapheme.CellWidth('a', nil), 1)
	assert.Equal(t, grapheme.CellWidth(0, nil), 0)
	assert.Equal(t, grapheme.CellWidth(-1, nil), 0)
	assert.Equal(t, grapheme.CellWidth('\u4e16', nil), 2)
	assert.Equal(t, grapheme.CellWidth('\u200d', []rune{'\u4e16'}), 0)
	assert.Equal(t, grapheme.CellWidth('e', []rune{'\u0301'}), 1)
	assert.Equal(t, grapheme.CellWidth('\u2764', []rune{'\ufe0f'}), 2)
	assert.Equal(t, grapheme.CellWidth('\U0001F469', []rune{'\u200d', '\U0001F680'}), 2)
}

// All and CellWidth agree on the width of every cluster.
func TestWidthsAgree(t *testing.T) {
	runes := []rune{'e', '\u0301', '\U0001F3FD', '\u093e', '\u0600', '\u4e16', '\u200d', '\ufe0f', '\u2764', '\U0001F1EC', '\r', '\n', '\u1100', '\u1161'}
	for _, a := range runes {
		for _, b := range runes {
			for _, c := range runes {
				for cluster, w := range grapheme.All(string([]rune{a, b, c})) {
					mainc, combc := grapheme.Split(cluster)
					assert.Equal(t, grapheme.CellWidth(mainc, combc), w, "%q", cluster)
				}
			}
		}
	}
}

func TestSplit(t *testing.T) {
	r, rest := grapheme.Split("a")
	assert.Equal(t, r, 'a')
	assert.That(t, rest == nil, "a lone rune needs no slice")
	r, rest = grapheme.Split(astronaut)
	assert.Equal(t, r, '\U0001F469')
	assert.EqualArrays(t, rest, []rune{'\u200d', '\U0001F680'})
}

func TestTruncate(t *testing.T) {
	for _, tc := range []struct {
		in   string
		w    int
		tail string
		want string
	}{
		{"abc", 3, "..", "abc"},
		{"abcd", 3, "..", "a.."},
		{"abcd", 3, "", "abc"},
		{"abc", 1, "..", "."}, // no room for the whole tail
		{"abc", 0, "..", ""},
		{"abc", -2, "..", ""},
		{astronaut + astronaut, 3, "", astronaut}, // no half emoji
		{"a" + heart, 2, "", "a"},
		{"a" + astronaut + "bc", 4, "..", "a.."},
	} {
		got := grapheme.Truncate(tc.in, tc.w, tc.tail)
		assert.Equal(t, got, tc.want)
		assert.That(t, grapheme.Width(got) <= max(tc.w, 0), "%q is too wide", got)
	}
}

// The clusters put together are the string again, and none is wider than two
// columns.
func FuzzAll(f *testing.F) {
	for _, s := range []string{"plain", acuteE, heart, astronaut + flag, "\r\n\t\x1b[31m", "\xf0\x9f", hangul} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		var b strings.Builder
		sum := 0
		for c, w := range grapheme.All(s) {
			if c == "" || w < 0 || w > 2 {
				t.Fatalf("cluster %q of width %d", c, w)
			}
			b.WriteString(c)
			sum += w
		}
		if b.String() != s || sum != grapheme.Width(s) {
			t.Fatalf("%q came back as %q, width %d vs %d", s, b.String(), sum, grapheme.Width(s))
		}
	})
}

func BenchmarkWidth(b *testing.B) {
	for name, s := range map[string]string{
		"ascii": strings.Repeat("src/commands/tree.go ", 5),
		"emoji": strings.Repeat("fix "+astronaut+" ", 12),
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				grapheme.Width(s)
			}
		})
	}
}
