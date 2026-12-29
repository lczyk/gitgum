// Package grapheme splits text into grapheme clusters, what a reader sees as
// one character, and measures them in terminal columns. An emoji built from
// several runes is one cluster, as is a letter with its accents.
//
// Terminals don't all agree on the width of a cluster. Here it is never more
// than two columns.
package grapheme

import (
	"iter"
	"strings"
	"unicode/utf8"

	"github.com/mattn/go-runewidth"
	"github.com/rivo/uniseg"
)

// emojiPresentation after a rune asks for its colour emoji form, which takes
// two columns.
const emojiPresentation = '\ufe0f'

// All yields each grapheme cluster of s and its width in columns, at most two.
// Control characters and clusters that start with a zero-width rune take none.
func All(s string) iter.Seq2[string, int] {
	return func(yield func(string, int) bool) {
		s, state := s, -1
		for len(s) > 0 {
			var cluster string
			// PERF: an ascii character before another one is a cluster by itself, except in "\r\n".
			if s[0] < utf8.RuneSelf && s[0] != '\r' && (len(s) == 1 || s[1] < utf8.RuneSelf) {
				cluster, s, state = s[:1], s[1:], -1
			} else {
				cluster, s, _, state = uniseg.FirstGraphemeClusterInString(s, state)
			}
			if !yield(cluster, clusterWidth(cluster)) {
				return
			}
		}
	}
}

// Width returns the columns s takes.
func Width(s string) int {
	total := 0
	// PERF: printable ascii is one column a byte. The last one before something
	// else can be the start of a cluster.
	for total < len(s) && isPrintableASCII(s[total]) {
		total++
	}
	if total == len(s) {
		return total
	}
	total = max(0, total-1)
	for _, w := range All(s[total:]) {
		total += w
	}
	return total
}

// CellWidth returns the columns of a cluster split into mainc and combc, as
// tcell's SetContent takes it. Returns 0 when mainc has no width.
func CellWidth(mainc rune, combc []rune) int {
	if len(combc) == 0 {
		return runewidth.RuneWidth(mainc)
	}
	return clusterWidth(string(mainc) + string(combc))
}

// Split breaks a cluster into its first rune and the rest, as tcell's
// SetContent takes it.
func Split(cluster string) (mainc rune, combc []rune) {
	mainc, size := utf8.DecodeRuneInString(cluster)
	if size < len(cluster) {
		combc = []rune(cluster[size:])
	}
	return mainc, combc
}

// Truncate cuts s to at most w columns, ending it in tail if anything was
// cut. A tail that doesn't fit is cut too, and it must not start with a mark
// that would join the text before it.
func Truncate(s string, w int, tail string) string {
	if len(s) <= w { // a column takes at least one byte
		return s
	}
	if tail != "" {
		tail = Truncate(tail, w, "")
	}
	room := w - Width(tail)
	total, end := 0, 0
	for cluster, cw := range All(s) {
		total += cw
		if total > w {
			return s[:end] + tail
		}
		if total <= room {
			end += len(cluster)
		}
	}
	return s
}

func isPrintableASCII(c byte) bool { return ' ' <= c && c <= '~' }

func clusterWidth(cluster string) int {
	if len(cluster) == 1 && isPrintableASCII(cluster[0]) {
		return 1
	}
	r, size := utf8.DecodeRuneInString(cluster)
	if size == len(cluster) {
		return runewidth.RuneWidth(r)
	}
	if runewidth.RuneWidth(r) == 0 {
		return 0
	}
	w := runewidth.StringWidth(cluster)
	if w == 1 && strings.ContainsRune(cluster, emojiPresentation) {
		return 2
	}
	return min(w, 2)
}
