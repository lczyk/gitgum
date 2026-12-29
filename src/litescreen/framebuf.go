package litescreen

import (
	"strconv"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/gitgum/src/litescreen/ansi"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
	"github.com/mattn/go-runewidth"
)

// cell is one character on the grid.
//
// PERF: tcell.Style alone is 72 bytes. Packed, without pointers and without
// padding, a big grid stays small, the garbage collector skips it, and == is a
// plain memory comparison.
type cell struct {
	mainc   rune   // ' ' for whatever has to be drawn blank
	cluster uint32 // index into framebuf.clusters, 0 for a single rune
	fg, bg  uint32 // see packColor
	attrs   uint16
	width   uint16 // columns, 1 or 2, and 0 only in unknown
}

var (
	blank = cell{mainc: ' ', width: 1}
	// unknown is what front holds where it can't tell what the terminal shows.
	// It equals no cell of back, so the next flush draws there.
	unknown = cell{}
)

func (c cell) sameStyle(d cell) bool {
	return c.fg == d.fg && c.bg == d.bg && c.attrs == d.attrs
}

func (c cell) style() tcell.Style {
	return tcell.StyleDefault.Foreground(unpackColor(c.fg)).Background(unpackColor(c.bg)).
		Attributes(tcell.AttrMask(c.attrs))
}

// packColor squeezes a tcell.Color into 32 bits: the low 24 are the palette
// index or the RGB channels, and the flags tcell keeps from bit 32 up follow.
func packColor(c tcell.Color) uint32 { return uint32(c&0xffffff) | uint32(c>>32)<<24 }

func unpackColor(c uint32) tcell.Color {
	return tcell.Color(c&0xffffff) | tcell.Color(c>>24)<<32
}

// cluster is a character of several runes.
type cluster struct {
	text  string
	width uint16
	// spread is the most columns it takes on a terminal that draws its runes
	// one by one.
	spread int
}

// minClusters is the fewest clusters to hold before looking for ones that are no
// longer on the grid.
const minClusters = 1024

// framebuf is the rendering compositor: holds the back (intended) and front
// (last-drawn) cell grids and produces ANSI byte streams that transform
// front into back. Separate from Screen so the diff/SGR/wide-rune logic
// is testable without /dev/tty.
type framebuf struct {
	width, height int
	back, front   [][]cell

	// clusters holds each cluster once, from index 1 on, and clusterIDs finds
	// them by text. At maxClusters the ones no longer used are dropped.
	clusters    []cluster
	clusterIDs  map[string]uint32
	maxClusters int

	// Cursor state last emitted to the terminal -- the cursor's analogue of
	// front. Without it flushTo can't tell "nothing changed at all" from
	// "no cell changed but the cursor moved", so it would have to emit the
	// hide/reposition/show framing on every call; at redraw rates that framing
	// alone is a visible cursor blink. After resize or invalidate every cell
	// is drawn, and the cursor with them.
	frontCX, frontCY   int
	frontCursorVisible bool
}

func newFramebuf(w, h int) *framebuf {
	f := &framebuf{clusters: make([]cluster, 1), maxClusters: minClusters}
	f.resize(w, h)
	return f
}

func newGrid(w, h int) [][]cell {
	cells := make([]cell, w*h)
	rows := make([][]cell, h)
	for y := range rows {
		rows[y] = cells[y*w : (y+1)*w : (y+1)*w]
	}
	return rows
}

// resize (re)allocates the buffers to the given dimensions: front all unknown,
// so the next flush emits every cell, and back blank.
func (f *framebuf) resize(w, h int) {
	f.width, f.height = w, h
	f.front, f.back = newGrid(w, h), newGrid(w, h)
	f.clear()
}

// invalidate marks every front cell as unknown, so the next flush re-emits the
// whole grid, and the cursor with it, instead of a diff. Used by Sync to paint
// over writes from another process that the diff can't know about.
func (f *framebuf) invalidate() {
	for _, row := range f.front {
		clear(row)
	}
}

// clear blanks the back buffer.
func (f *framebuf) clear() {
	for _, row := range f.back {
		for x := range row {
			row[x] = blank
		}
	}
}

// set writes a character into the back buffer, ignoring out-of-range
// coordinates.
//
// Control runes and zero-width runes (combining marks, zero-width space,
// joiners) become a blank when they come first. Emitted raw, a control desyncs
// the terminal (a stray ESC starts an escape sequence, TAB/CR move the cursor),
// and a zero-width rune merges into the glyph to the left without filling its
// own column. Either way the cell-grid model breaks. Content strings can carry
// them, filenames from find for example.
//
// A 2-column character in the last column becomes a blank too, as its second half
// has no room; terminals disagree on clip vs wrap vs shift (fzf does the same).
func (f *framebuf) set(x, y int, mainc rune, combc []rune, style tcell.Style) {
	if x < 0 || x >= f.width || y < 0 || y >= f.height {
		return
	}
	id, width := uint32(0), uint16(1)
	if mainc < ' ' || mainc > '~' || len(combc) > 0 {
		if id = f.intern(mainc, combc); id != 0 {
			width = f.clusters[id].width
		} else {
			width = uint16(runewidth.RuneWidth(mainc))
		}
		if width == 0 || width > 1 && x == f.width-1 {
			mainc, id, width = ' ', 0, 1
		}
	}
	fg, bg, attrs := style.Decompose()
	// PERF: setting the fields in place is faster than copying a new cell.
	c := &f.back[y][x]
	c.mainc, c.cluster, c.width = mainc, id, width
	c.fg, c.bg, c.attrs = packColor(fg), packColor(bg), uint16(attrs)
}

// intern returns the index of a cluster in f.clusters, or 0 when it comes down
// to its first rune. Controls inside a cluster are dropped, for the reasons
// given on set.
func (f *framebuf) intern(mainc rune, combc []rune) uint32 {
	if len(combc) == 0 {
		return 0
	}
	var scratch [64]byte
	text := utf8.AppendRune(scratch[:0], mainc)
	first := len(text)
	spread := runewidth.RuneWidth(mainc)
	for _, r := range combc {
		if unicode.IsControl(r) {
			continue
		}
		text = utf8.AppendRune(text, r)
		spread += runewidth.RuneWidth(r)
		if r == '\ufe0f' {
			spread++ // asks for the emoji form of the rune before, which can be wider
		}
	}
	if len(text) == first {
		return 0
	}
	if id, ok := f.clusterIDs[string(text)]; ok {
		return id
	}
	if len(f.clusters) >= f.maxClusters {
		f.dropUnusedClusters()
	}
	s := string(text)
	return f.addCluster(cluster{text: s, width: uint16(grapheme.CellWidth(mainc, []rune(s[first:]))), spread: spread})
}

func (f *framebuf) addCluster(c cluster) uint32 {
	if f.clusterIDs == nil {
		f.clusterIDs = map[string]uint32{}
	}
	id := uint32(len(f.clusters))
	f.clusters = append(f.clusters, c)
	f.clusterIDs[c.text] = id
	return id
}

// dropUnusedClusters keeps only the clusters on either grid, or a program that
// runs for long on changing text would collect them without end.
func (f *framebuf) dropUnusedClusters() {
	old := f.clusters
	f.clusters = make([]cluster, 1, minClusters)
	clear(f.clusterIDs)
	moved := map[uint32]uint32{0: 0}
	for _, grid := range [][][]cell{f.back, f.front} {
		for _, row := range grid {
			for x := range row {
				id, ok := moved[row[x].cluster]
				if !ok {
					id = f.addCluster(old[row[x].cluster])
					moved[row[x].cluster] = id
				}
				row[x].cluster = id
			}
		}
	}
	f.maxClusters = max(minClusters, 2*len(f.clusters))
}

// bufPool reuses output buffers across Show/Sync calls. The hot path emits a
// few KB on diff redraws and a few bytes per cell on full repaints.
var bufPool = sync.Pool{
	New: func() any { return new([]byte) },
}

// Per-frame framing.
//
// ?2026h/l is DEC synchronized output (BSU/ESU): the terminal buffers
// everything between them and presents it in one go. Without it a frame is
// displayed as it arrives, so the cursor is visibly absent for as long as the
// payload takes to land -- on a full repaint that is tens of KB, and at redraw
// rates it reads as a blinking cursor. Terminals that don't implement mode
// 2026 ignore the sequence, same as any other unknown private mode.
//
// ?25l hides the cursor for terminals without 2026; ?7l disables auto-wrap
// (DECAWM) while drawing. Without ?7l, emitting a cell in the bottom-right
// corner advances the cursor to a new line -- at the bottom of the terminal
// that triggers a scroll, which moves our region under us and corrupts
// subsequent renders. Auto-wrap always comes back before endFrame, the
// cursor only if it is visible.
const (
	beginFrame = "\x1b[?2026h\x1b[?25l\x1b[?7l"
	endFrame   = "\x1b[?2026l"
)

// forgetWideAt marks the far half of a wide character drawn at front (x, y) as
// unknown. front stores the same cell in both halves, so a phantom slot looks
// like a left half; forgetting one column past a phantom costs a spurious
// re-emit of that cell and nothing else.
func (f *framebuf) forgetWideAt(x, y int) {
	if f.front[y][x].width > 1 && x+1 < f.width {
		f.front[y][x+1] = unknown
	}
}

// cursorInSync reports whether the terminal's cursor already is where this
// frame wants it. Position is only compared when the cursor is visible: while
// hidden it can sit anywhere, since the next visible frame repositions it.
func (f *framebuf) cursorInSync(cx, cy int, visible bool) bool {
	return f.frontCursorVisible == visible && (!visible || f.frontCX == cx && f.frontCY == cy)
}

// pen is the output of one frame, and what it did to the terminal so far.
type pen struct {
	out     []byte
	yOrigin int
	x, y    int  // where the cursor is, x -1 when that isn't certain
	style   cell // has the style in effect, unknown before the first
}

// moveTo puts the cursor on a cell. CUP is 1-indexed and absolute; yOrigin
// shifts row 0 to the region's first terminal row. Moving right on
// the same row has a shorter sequence.
func (p *pen) moveTo(x, y int) {
	switch {
	case p.x == x && p.y == y:
		return
	case p.y == y && p.x >= 0 && p.x < x:
		p.out = append(p.out, "\x1b["...)
		if n := x - p.x; n > 1 {
			p.out = strconv.AppendInt(p.out, int64(n), 10)
		}
		p.out = append(p.out, 'C')
	default:
		p.out = append(p.out, "\x1b["...)
		p.out = strconv.AppendInt(p.out, int64(p.yOrigin+y+1), 10)
		p.out = append(p.out, ';')
		p.out = strconv.AppendInt(p.out, int64(x+1), 10)
		p.out = append(p.out, 'H')
	}
	p.x, p.y = x, y
}

func (p *pen) setStyle(c cell) {
	if p.style != unknown && p.style.sameStyle(c) {
		return
	}
	p.style = c
	at := len(p.out)
	p.out = ansi.AppendSGR(p.out, c.style())
	if len(p.out) == at {
		p.out = append(p.out, "\x1b[m"...)
		return
	}
	// "\x1b[1m" on its own would add to the style before, "\x1b[0;1m" replaces it
	p.out = append(p.out, "0;"...)
	copy(p.out[at+4:], p.out[at+2:])
	p.out[at+2], p.out[at+3] = '0', ';'
}

// flushTo appends the front-to-back transform to buf, and updates front to
// match back. It appends nothing at all when the frame is a no-op, so an idle
// screen is silent on the wire.
//
// Callers must invalidate the front buffer whenever yOrigin moves: the
// cell diff and the cursor-sync check assume the region has not shifted
// underneath them. Screen.handleResize moves it and resizes the grid in one step.
func (f *framebuf) flushTo(buf []byte, yOrigin, cx, cy int, cursorVisible bool) []byte {
	frameAt := len(buf)
	p := pen{out: append(buf, beginFrame...), yOrigin: yOrigin, x: -1}
	bodyAt := len(p.out)
	for y := range f.height {
		f.flushRow(&p, y)
	}

	if len(p.out) == bodyAt && f.cursorInSync(cx, cy, cursorVisible) {
		return p.out[:frameAt]
	}

	if p.style != unknown && !p.style.sameStyle(blank) {
		p.out = append(p.out, "\x1b[m"...)
	}
	p.out = append(p.out, "\x1b[?7h"...) // restore auto-wrap
	if cursorVisible {
		p.x = -1
		p.moveTo(cx, cy)
		p.out = append(p.out, "\x1b[?25h"...)
	}
	p.out = append(p.out, endFrame...)

	f.frontCX, f.frontCY = cx, cy
	f.frontCursorVisible = cursorVisible
	return p.out
}

func (f *framebuf) flushRow(p *pen, y int) {
	back, front := f.back[y], f.front[y]
	tail := -1 // where the blank end of the row starts, once it is needed
	for x := 0; x < len(back); x++ {
		c := back[x]
		if c == front[x] {
			// front[x] can't be the far half of a wide character at x-1 here:
			// whatever was drawn over x-1 has forgotten it.
			x += int(c.width) - 1
			continue
		}

		if tail < 0 {
			for tail = len(back); tail > x && back[tail-1] == blank; {
				tail--
			}
		}
		if x >= tail && len(back)-x > len("\x1b[K") {
			p.moveTo(x, y)
			p.setStyle(blank)
			p.out = append(p.out, "\x1b[K"...)
			copy(front[x:], back[x:])
			return
		}

		// Writing a cell destroys any wide character it overlaps: terminals
		// blank both halves when either is overwritten. Forget the other half
		// in front so the diff re-emits it rather than trusting a glyph that is
		// no longer on screen.
		f.forgetWideAt(x, y)
		if c.width > 1 {
			f.forgetWideAt(x+1, y)
		}

		p.moveTo(x, y)
		p.setStyle(c)
		front[x] = c
		if c.cluster != 0 {
			f.drawCluster(p, x, y, c)
		} else {
			p.out = utf8.AppendRune(p.out, c.mainc)
			if c.mainc <= '~' && x+1 < len(back) {
				p.x++
			} else {
				p.x = -1 // some widths differ by terminal, and the last column doesn't advance
			}
		}
		if c.width > 1 {
			front[x+1] = c // the phantom slot
			x++
		}
	}
}

func (f *framebuf) drawCluster(p *pen, x, y int, c cell) {
	cl := &f.clusters[c.cluster]
	// Terminals disagree on the width of a cluster. One that draws a
	// 2-column cluster in one column leaves old content in the second,
	// so blank both first.
	if cl.width > 1 {
		p.out = append(p.out, "  "...)
		p.x = -1
		p.moveTo(x, y)
	}
	p.out = append(p.out, cl.text...)
	p.x = -1
	// A terminal that draws the runes of a cluster one by one paints over the
	// cells to its right. Forget those, so they are drawn again on top.
	for i := x + int(cl.width); i < min(x+cl.spread, f.width); i++ {
		f.forgetWideAt(i, y)
		f.front[y][i] = unknown
	}
}
