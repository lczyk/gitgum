package strutil

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SplitTrimmedLines splits s on newlines, trims whitespace from each line, and
// drops the empty ones. The trimming is why the name says so: it would eat the
// leading space of a porcelain status code, so anything parsing those wants a
// raw split instead.
func SplitTrimmedLines(s string) []string {
	var lines []string
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// Printable returns s with control characters and invalid UTF-8 spelled out as \xNN,
// so that text from someone else's commit can't drive the terminal. Tabs become
// spaces.
func Printable(s string) string {
	if utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) == -1 {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '\t':
			b.WriteByte(' ')
		case r == utf8.RuneError && !strings.HasPrefix(s[i:], "\uFFFD"):
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
