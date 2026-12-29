package fuzzyfinder

import (
	"slices"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
)

// minQueryCols is the width kept for the query, cursor included, if the screen
// has it. To make room the page indicator is left out first, then the counts, and
// then the prompt is cut.
const minQueryCols = 10

// drawQueryLocked draws the part of the query around the cursor from column col
// to the edge, and places the cursor.
// Caller must hold f.stateMu.
func (f *finder) drawQueryLocked(col, row, width int) {
	s := &f.state
	cols := max(width-col, 1)
	cursor := grapheme.Width(string(s.input[:s.x]))
	atCursor := max(grapheme.Width(string(s.input[s.x:s.x+firstClusterLen(s.input[s.x:])])), 1)

	// Scroll no further than it takes to show the character at the cursor, and
	// leave no gap at the end that text could fill.
	end := grapheme.Width(string(s.input)) + 1
	left := min(s.queryLeft, max(end-cols, 0))
	left = min(max(left, cursor+atCursor-cols), cursor)
	s.queryLeft = left

	negated := negRuneMask(s.input, f.negate())
	at := -left
	i := 0 // rune index of the cluster
	for cluster, w := range grapheme.All(string(s.input)) {
		if w > 0 && at >= 0 && at+w <= cols {
			style := tcell.StyleDefault.Foreground(tcell.ColorDefault).Background(tcell.ColorDefault).Bold(true)
			if negated != nil && negated[i] {
				// Visual feedback that this term is negated. Red when colour is
				// allowed; strike-through when NO_COLOR, so the cue survives in
				// a monochrome terminal.
				if noColor() {
					style = style.StrikeThrough(true)
				} else {
					style = style.Foreground(tcell.ColorRed)
				}
			}
			f.setCluster(col+at, row, cluster, style)
		}
		at += w
		i += utf8.RuneCountInString(cluster)
	}
	f.term.ShowCursor(col+cursor-left, row)
}

// insertLocked inserts r at the cursor. In a paste, a rune that joins the cluster
// after the cursor leaves the cursor inside it, so that the runes that follow
// still go before that text. pasteLocked moves the cursor out at the end.
// Caller must hold f.stateMu.
func (f *finder) insertLocked(r rune) {
	s := &f.state
	s.input = slices.Insert(s.input, s.x, r)
	s.x++
	if !s.pasting && s.x < len(s.input) { // PERF: at the end, where most typing is, x can't be inside a cluster
		s.x = clusterEnd(s.input, s.x)
	}
}

// pasteScreen is what a Screen needs on top to tell pasted text from typed.
// tcell.Screen and litescreen.Screen both have it.
type pasteScreen interface {
	EnablePaste()
}

// pastedKeyLocked handles a key that is part of pasted text. Line ends and tabs
// separate words rather than picking or selecting an item, and other keys that
// aren't text do nothing. The keys that abort never get here, so there is a way
// out if the end of the paste is lost.
// Caller must hold f.stateMu.
func (f *finder) pastedKeyLocked(e *tcell.EventKey) {
	s := &f.state
	switch {
	case e.Key() == tcell.KeyEnter || e.Key() == tcell.KeyCtrlJ || e.Key() == tcell.KeyTab:
		s.pasteGap = true
	case isText(e):
		f.fillPasteGapLocked(e.Rune())
		f.insertLocked(e.Rune())
	}
}

// pasteLocked handles the start or the end of pasted text.
// Caller must hold f.stateMu.
func (f *finder) pasteLocked(start bool) {
	s := &f.state
	if s.x < len(s.input) {
		f.fillPasteGapLocked(s.input[s.x])
	}
	s.pasting, s.pasteGap = start, false
	s.x = clusterEnd(s.input, s.x)
}

// fillPasteGapLocked inserts one space for the line ends and tabs just pasted, if
// neither the rune before the cursor nor next, the one after, is white space.
// Caller must hold f.stateMu.
func (f *finder) fillPasteGapLocked(next rune) {
	s := &f.state
	if s.pasteGap && s.x > 0 && !unicode.IsSpace(s.input[s.x-1]) && !unicode.IsSpace(next) {
		f.insertLocked(' ')
	}
	s.pasteGap = false
}

// isText reports whether e types its rune. Ctrl-letter events carry the letter
// as their rune and Alt-x carries x, but neither is text.
func isText(e *tcell.EventKey) bool {
	return e.Key() == tcell.KeyRune && e.Modifiers()&^tcell.ModShift == 0 && e.Rune() != 0
}
