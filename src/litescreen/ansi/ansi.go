// Package ansi parses SGR (Select Graphic Rendition) escape sequences out
// of a string and produces a stream of styled runes suitable for feeding
// into a cell-based renderer like litescreen.
//
// Scope: SGR (CSI ... m) sequences only. Other escape sequences (cursor
// moves, mode changes, OSC and DCS strings) are recognised by their framing
// and discarded -- they don't produce runes and don't affect the carried
// style. Bare bytes pass through as runes (UTF-8 decoded).
//
// Reset semantics: SGR 0 (or empty params, which CSI treats as 0) resets
// the carried style to the base style passed to Parse / WriteToScreen.
package ansi

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
)

// StyledRune is a rune with its computed style after SGR application.
type StyledRune struct {
	R     rune
	Style tcell.Style
}

// Parse converts s into a slice of styled runes. base is the starting style
// applied before any SGR sequence; SGR 0 / empty params reset back to it.
// Non-SGR escapes are skipped (consumed, discarded).
func Parse(s string, base tcell.Style) []StyledRune {
	out := make([]StyledRune, 0, len(s))
	walk(s, base, func(text string, st tcell.Style) {
		for _, r := range text {
			out = append(out, StyledRune{R: r, Style: st})
		}
	})
	return out
}

// StyleSpan is a run of consecutive runes sharing one style. It covers rune
// indices from Start up to the next span's Start, or to the end of the input
// for the last span.
type StyleSpan struct {
	Start int
	Style tcell.Style
}

// ParseStyles is Parse for callers that already hold the text and want only
// its styling: one entry per style change rather than one per rune. tcell.Style
// is 72 bytes, so a StyledRune spends 80 to carry 4 bytes of payload; on a
// coloured list of any size that difference is most of what the caller ends up
// holding. Indices line up with Strip's output, which walks the same way.
func ParseStyles(s string, base tcell.Style) []StyleSpan {
	if s == "" {
		return nil
	}
	// A span needs a style change to open it and a change needs an escape to
	// introduce it, so the escape count bounds the answer. Counting them up
	// front is a cheap byte scan against the regrowth it saves on heavily
	// coloured input.
	out := make([]StyleSpan, 0, strings.Count(s, "\x1b")+1)
	i := 0
	walk(s, base, func(text string, st tcell.Style) {
		if len(out) == 0 || out[len(out)-1].Style != st {
			out = append(out, StyleSpan{Start: i, Style: st})
		}
		i += utf8.RuneCountInString(text)
	})
	if len(out) == 0 {
		return nil // no runes: nothing to hand back, and nothing worth keeping
	}
	return out
}

// StyleAt returns the style covering rune index i. base covers anything ahead
// of the first span, which is also what an empty spans slice means.
func StyleAt(spans []StyleSpan, i int, base tcell.Style) tcell.Style {
	if len(spans) == 0 || i < spans[0].Start {
		return base
	}
	k := sort.Search(len(spans), func(k int) bool { return spans[k].Start > i })
	return spans[k-1].Style
}

// WriteToScreen feeds the characters of s into set, which can be a screen's
// SetContent, starting at (x0, y) and advancing rightwards by the width of
// each. A cluster of several runes goes in one call, in the style of its first
// rune. Newlines (\n) move to (x0, y+1). Carriage returns (\r) reset column to
// x0 without changing row. Other C0 controls and DEL take one column. What has
// no width (C1 controls, marks with nothing to sit on) is dropped.
// Returns the final cursor position after the last character.
func WriteToScreen(set func(x, y int, mainc rune, combc []rune, style tcell.Style), x0, y int, s string, base tcell.Style) (int, int) {
	x := x0
	spans := ParseStyles(s, base)
	i := 0 // rune index of the cluster
	for cluster, w := range grapheme.All(Strip(s)) {
		switch cluster {
		case "\r\n", "\n":
			x = x0
			y++
		case "\r":
			x = x0
		default:
			if c := cluster[0]; c < 0x20 || c == 0x7f {
				w = 1
			}
			if w > 0 {
				mainc, combc := grapheme.Split(cluster)
				set(x, y, mainc, combc, StyleAt(spans, i, base))
				x += w
			}
		}
		i += utf8.RuneCountInString(cluster)
	}
	return x, y
}

// walk drives the parser, calling emit for the text (including newlines)
// between escapes, with its style. The text is never empty, and it can hold
// invalid UTF-8. Pure -- no allocations beyond what the callback does.
func walk(s string, base tcell.Style, emit func(string, tcell.Style)) {
	cur := base
	for s != "" {
		esc := strings.IndexByte(s, 0x1b)
		if esc < 0 {
			emit(s, cur)
			return
		}
		if esc > 0 {
			emit(s[:esc], cur)
			s = s[esc:]
		}
		if consumed, style, ok := handleEscape(s, cur, base); ok {
			cur = style
			s = s[consumed:]
		} else {
			// unrecognised escape: drop the ESC byte so it can't corrupt
			// downstream rendering
			s = s[1:]
		}
	}
}

// handleEscape inspects an escape sequence at the start of s (which begins
// with ESC). Returns bytes consumed, the new style, and whether the
// sequence was recognised. Unknown sequences still return ok=true with
// the carried style, so the caller can advance past them.
func handleEscape(s string, cur, base tcell.Style) (int, tcell.Style, bool) {
	if len(s) < 2 {
		return 0, cur, false
	}
	switch c := s[1]; {
	case c == '[':
		return handleCSI(s, cur, base)
	case c == ']', c == 'P', c == 'X', c == '^', c == '_':
		return handleString(s), cur, true
	case c >= 0x20 && c <= 0x2f:
		// nF escape (ECMA-35): intermediates 0x20-0x2f, then one final byte
		// 0x30-0x7e. Charset designations like the ESC ( B in xterm's sgr0
		// live here. Consume through the final byte, ignore.
		i := 2
		for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
			i++
		}
		if i < len(s) && s[i] >= 0x30 && s[i] <= 0x7e {
			i++
		}
		return i, cur, true
	case c >= 0x30 && c <= 0x7e:
		// Two-char escape (ESC X). Consume both, ignore.
		return 2, cur, true
	default:
		// ESC followed by a control byte or a non-ASCII byte is not a
		// sequence at all. Drop the ESC alone and leave the byte for the
		// rune decoder.
		return 0, cur, false
	}
}

// handleCSI parses a CSI sequence starting at s[0] == ESC, s[1] == '['.
// Returns bytes consumed (including the final byte) and the post-sequence
// style. Only SGR ('m') sequences mutate style; others are consumed
// untouched.
func handleCSI(s string, cur, base tcell.Style) (int, tcell.Style, bool) {
	// Find final byte in range 0x40..0x7E. Params are everything between
	// '[' and the final byte (intermediate bytes 0x20..0x2F allowed but
	// rare for SGR).
	i := 2
	for i < len(s) {
		c := s[i]
		if c >= 0x40 && c <= 0x7e {
			final := c
			params := s[2:i]
			// A private-parameter marker (0x3c-0x3f: < = > ?) makes the
			// sequence vendor-specific whatever its final byte; xterm's
			// "CSI > 4 ; 2 m" is a keyboard setting, not SGR.
			private := len(params) > 0 && params[0] >= 0x3c && params[0] <= 0x3f
			if final == 'm' && !private {
				return i + 1, applySGR(params, cur, base), true
			}
			return i + 1, cur, true
		}
		i++
	}
	// No final byte found; treat as malformed and consume everything.
	return len(s), cur, true
}

// handleString consumes a control string: OSC, DCS, SOS, PM or APC, up to
// its ST. Returns bytes consumed. None of them affects SGR style.
func handleString(s string) int {
	i := 2
	for i < len(s) {
		// BEL also ends an OSC, but is payload in the others
		if s[i] == 0x07 && s[1] == ']' {
			return i + 1
		}
		// ST terminator: ESC \
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
			return i + 2
		}
		i++
	}
	return len(s)
}

// applySGR processes a semicolon-separated parameter string from a CSI ... m
// sequence and mutates the carried style accordingly. Empty params
// (e.g. "\x1b[m") are treated as SGR 0 / reset.
//
// Single-pass: parses ints directly out of params w/out allocating an
// intermediate []string or []int. Extended-color (38/48) sub-sequences
// consume the following 1+1 (5;N) or 1+3 (2;R;G;B) params via a small
// state machine kept on the stack.
func applySGR(params string, cur, base tcell.Style) tcell.Style {
	if params == "" {
		return base
	}
	st := cur
	// extended-color state: when role != 0 the next params feed a 38/48/58
	// sub-sequence rather than the top-level switch.
	//   role:    1 = fg (38), 2 = bg (48), 3 = underline colour (58, read
	//            past but not applied), 0 = none
	//   mode:    5 = 256-color, 2 = truecolor, 0 = awaiting selector
	//   need:    params still expected for current sub-sequence
	//   buf:     accumulated R,G,B (mode 2) or N (mode 5)
	//   skipID:  the next sub-param is a T.416 colour-space id to discard
	var role, mode, need, bufLen int
	var skipID bool
	var buf [3]int
	// scan params: parse decimal ints separated by ';' or ':'. Empty /
	// non-numeric -> 0. Colon is the ITU T.416 sub-parameter separator
	// (kitty-style "38:5:196"); treating it like ';' parses colours
	// correctly. Sub-parameters of anything else belong to that attribute
	// and are skipped, but for the 0 that turns underline off.
	n := 0
	for i := 0; i <= len(params); i++ {
		if i < len(params) {
			c := params[i]
			if c >= '0' && c <= '9' {
				n = n*10 + int(c-'0')
				continue
			}
			if c != ';' && c != ':' {
				// non-numeric, non-separator byte: skip silently
				continue
			}
		}
		// boundary: process accumulated n
		if role != 0 {
			if mode == 0 {
				switch n {
				case 5:
					mode, need = 5, 1
				case 2:
					mode, need = 2, 3
					// T.416's colon form may carry a colour-space id ahead of
					// the channels ("38:2::r:g:b"); a colon group with four or
					// more sub-params after the 2 has one. Lookahead is the
					// only way to tell it from the three-channel kitty form.
					skipID = i < len(params) && params[i] == ':' && colonFields(params[i+1:]) >= 4
				default:
					role, mode, need, bufLen = 0, 0, 0, 0
				}
			} else if skipID {
				skipID = false
			} else {
				buf[bufLen] = n
				bufLen++
				need--
				if need == 0 {
					var color tcell.Color
					ok := true
					switch mode {
					case 5:
						v := buf[0]
						if v < 0 || v > 255 {
							ok = false
						} else {
							color = tcell.PaletteColor(v)
						}
					case 2:
						color = tcell.NewRGBColor(clampChannel(buf[0]), clampChannel(buf[1]), clampChannel(buf[2]))
					}
					if ok {
						switch role {
						case 1:
							st = st.Foreground(color)
						case 2:
							st = st.Background(color)
						}
					}
					role, mode, need, bufLen = 0, 0, 0, 0
				}
			}
		} else {
			switch {
			case n == 0:
				st = base
			case n == 1:
				st = st.Bold(true)
			case n == 2:
				st = st.Dim(true)
			case n == 3:
				st = st.Italic(true)
			case n == 4:
				st = st.Underline(true)
			case n == 5, n == 6:
				st = st.Blink(true)
			case n == 7:
				st = st.Reverse(true)
			case n == 9:
				st = st.StrikeThrough(true)
			case n == 22:
				st = st.Bold(false).Dim(false)
			case n == 23:
				st = st.Italic(false)
			case n == 24:
				st = st.Underline(false)
			case n == 25:
				st = st.Blink(false)
			case n == 27:
				st = st.Reverse(false)
			case n == 29:
				st = st.StrikeThrough(false)
			case n >= 30 && n <= 37:
				st = st.Foreground(tcell.PaletteColor(n - 30))
			case n == 38:
				role, mode, need, bufLen = 1, 0, 1, 0
			case n == 39:
				st = st.Foreground(tcell.ColorDefault)
			case n >= 40 && n <= 47:
				st = st.Background(tcell.PaletteColor(n - 40))
			case n == 48:
				role, mode, need, bufLen = 2, 0, 1, 0
			case n == 49:
				st = st.Background(tcell.ColorDefault)
			case n == 58:
				role, mode, need, bufLen = 3, 0, 1, 0
			case n >= 90 && n <= 97:
				st = st.Foreground(tcell.PaletteColor(n - 90 + 8))
			case n >= 100 && n <= 107:
				st = st.Background(tcell.PaletteColor(n - 100 + 8))
			}
		}
		if role == 0 && i < len(params) && params[i] == ':' {
			subs, _, _ := strings.Cut(params[i+1:], ";")
			if n == 4 && subs == "0" {
				st = st.Underline(false)
			}
			i += 1 + len(subs)
		}
		n = 0
	}
	return st
}

// colonFields counts the colon-separated sub-params at the start of s, up to
// the next ';' or the end of the string.
func colonFields(s string) int {
	if j := strings.IndexByte(s, ';'); j >= 0 {
		s = s[:j]
	}
	return strings.Count(s, ":") + 1
}

// clampChannel bounds a truecolour channel to 0-255. tcell packs the three
// channels into one word, so an out-of-range value would bleed into its
// neighbour.
func clampChannel(v int) int32 {
	if v > 255 {
		return 255
	}
	return int32(v)
}

// StyleToSGR encodes a tcell.Style as the corresponding SGR escape sequence.
// Returns "" for the default style (no attrs, default fg+bg) so callers can
// skip writes when nothing needs to change. Inverse of the Parse direction.
func StyleToSGR(st tcell.Style) string {
	return string(AppendSGR(nil, st))
}

var sgrAttrs = [...]struct {
	attr tcell.AttrMask
	code byte
}{
	{tcell.AttrBold, '1'},
	{tcell.AttrDim, '2'},
	{tcell.AttrItalic, '3'},
	{tcell.AttrUnderline, '4'},
	{tcell.AttrBlink, '5'},
	{tcell.AttrReverse, '7'},
	{tcell.AttrStrikeThrough, '9'},
}

// AppendSGR is StyleToSGR for callers that build their output in a buffer.
func AppendSGR(b []byte, st tcell.Style) []byte {
	fg, bg, attr := st.Decompose()
	at := len(b)
	b = append(b, "\x1b["...)
	params := len(b)
	for _, a := range sgrAttrs {
		if attr&a.attr != 0 {
			b = append(b, a.code, ';')
		}
	}
	b = appendColor(b, fg, 30)
	b = appendColor(b, bg, 40)
	if len(b) == params {
		return b[:at]
	}
	b[len(b)-1] = 'm' // in place of the last separator
	return b
}

// appendColor appends the SGR parameters selecting c, each with a ';' after it,
// where base is 30 for the foreground and 40 for the background. The first 16
// palette entries use the classic 30-37/90-97 (40-47/100-107) codes so the
// terminal's own palette applies even where the extended forms are unsupported;
// the rest of the palette uses 38;5;n and RGB colours 38;2;r;g;b.
func appendColor(b []byte, c tcell.Color, base int) []byte {
	param := func(n int) { b = append(strconv.AppendInt(b, int64(n), 10), ';') }
	n := int(c - tcell.ColorValid)
	switch {
	case !c.Valid():
		// the default, or tcell's ColorReset and ColorNone
	case c > tcell.Color255:
		r, g, bl := c.RGB()
		param(base + 8)
		param(2)
		param(int(r))
		param(int(g))
		param(int(bl))
	case n < 8:
		param(base + n)
	case n < 16:
		param(base + 60 + n - 8)
	default:
		param(base + 8)
		param(5)
		param(n)
	}
	return b
}

// Strip removes ANSI escape sequences from s, returning only the rune
// payload. Convenience for callers that want plain text without styling. Valid
// UTF-8 without escapes comes back as it is, without a copy.
func Strip(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 && utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	walk(s, tcell.StyleDefault, func(text string, _ tcell.Style) {
		if utf8.ValidString(text) {
			b.WriteString(text)
			return
		}
		for _, r := range text { // invalid bytes become U+FFFD
			b.WriteRune(r)
		}
	})
	return b.String()
}
