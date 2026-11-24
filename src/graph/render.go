package graph

import "unsafe"

// Render produces output lines: graph glyphs and, on a node row with a Label,
// a space and that Label (in the style of `git log --graph --oneline` output).
// No line ends in padding.
// Style controls graph-glyph ANSI wrapping; pass the zero Style for plain
// ASCII. Labels are appended verbatim -- callers wanting per-segment
// coloring should embed ANSI escapes in Node.Label before calling Layout.
//
// Internally all lines are written into one shared []byte and the
// returned strings alias substrings of it. That keeps the alloc count
// O(1) in number of rows (a single backing buffer + the []string header
// plus a slots scratch slice), rather than O(rows).
func Render(lr LayoutResult, st Style) []string {
	if len(lr.Rows) == 0 {
		return nil
	}
	// Reused across rows; renderRowInto truncates to zero before refilling.
	slots := make([]Glyph, 0, 2*lr.Columns+4)
	// Rough estimate: 2 chars/col + per-row label budget. Over-allocate
	// modestly so the buffer rarely grows -- a few growslice events are
	// much cheaper than one alloc per row.
	estBytes := 0
	for _, row := range lr.Rows {
		estBytes += 2 * lr.Columns
		if row.Node != nil {
			estBytes += len(row.Node.Label) + 1
		}
		if styleOverhead := len(st.LinePrefix) + len(st.LineSuffix) + len(st.StarPrefix) + len(st.StarSuffix); styleOverhead > 0 {
			estBytes += styleOverhead * 4
		}
	}
	buf := make([]byte, 0, estBytes)
	offsets := make([]int, len(lr.Rows)+1)
	for i, row := range lr.Rows {
		offsets[i] = len(buf)
		buf = renderRowInto(buf, &slots, row, lr.Columns, st)
	}
	offsets[len(lr.Rows)] = len(buf)

	lines := make([]string, len(lr.Rows))
	for i := range lines {
		start, end := offsets[i], offsets[i+1]
		if start == end {
			continue // leave as ""
		}
		// unsafe.String aliases the backing array. Strings are
		// immutable so the caller cannot mutate buf via the lines;
		// buf itself is never mutated after this loop either.
		lines[i] = unsafe.String(&buf[start], end-start)
	}
	return lines
}

func renderRowInto(buf []byte, slotsBuf *[]Glyph, row Row, numCols int, st Style) []byte {
	// The row-walker emits a clean fixed grid, two slots per column: the
	// column's own glyph, then the half-slot to its right. That one is normally
	// a space, but the walker can place a crossing diagonal there (Gap) so it
	// weaves between two intact pipes.
	slots := (*slotsBuf)[:0]
	for c := range numCols {
		trailing := GlyphSpace
		if c < len(row.Gap) {
			trailing = row.Gap[c]
		}
		slots = append(slots, row.Glyphs[c], trailing)
	}
	*slotsBuf = slots

	// Draw through the rightmost glyph in either kind of slot, and no further:
	// a gap diagonal can sit past the last column that holds anything, and
	// whatever follows the last glyph is padding.
	end := len(slots)
	for end > 0 && slots[end-1] == GlyphSpace {
		end--
	}
	buf = writeSlotsTo(buf, slots[:end], st)

	// Label is opaque -- callers embed ANSI codes pre-Layout if they want
	// per-segment coloring.
	if row.Node != nil && row.Node.Label != "" {
		buf = append(buf, ' ')
		buf = append(buf, row.Node.Label...)
	}
	return buf
}

// writeSlotsTo emits glyph runs of identical Glyph as a single styled
// write. Lines (`|`/`/`/`\`) are wrapped with Style.LinePrefix/LineSuffix,
// stars with Style.StarPrefix/StarSuffix; spaces and unstyled cases go
// straight to the buffer. Split markers (`v`/`^`) stand in for a node that
// isn't there, so they take the star's styling.
func writeSlotsTo(buf []byte, slots []Glyph, st Style) []byte {
	if len(slots) == 0 {
		return buf
	}
	runStart := 0
	for i := 1; i <= len(slots); i++ {
		if i < len(slots) && slots[i] == slots[runStart] {
			continue
		}
		g := slots[runStart]
		n := i - runStart
		ch := g.String()
		switch g {
		case GlyphSpace:
			for range n {
				buf = append(buf, ' ')
			}
		case GlyphStar, GlyphV, GlyphCaret:
			if st.StarPrefix == "" && st.StarSuffix == "" {
				for range n {
					buf = append(buf, ch...)
				}
			} else {
				buf = append(buf, st.StarPrefix...)
				for range n {
					buf = append(buf, ch...)
				}
				buf = append(buf, st.StarSuffix...)
			}
		default: // pipe, slash, backslash
			if st.LinePrefix == "" && st.LineSuffix == "" {
				for range n {
					buf = append(buf, ch...)
				}
			} else {
				buf = append(buf, st.LinePrefix...)
				for range n {
					buf = append(buf, ch...)
				}
				buf = append(buf, st.LineSuffix...)
			}
		}
		runStart = i
	}
	return buf
}
