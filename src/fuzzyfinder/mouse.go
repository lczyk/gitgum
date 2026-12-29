package fuzzyfinder

import "github.com/gdamore/tcell/v2"

// mouseScreen is the optional half of a Screen that can report the mouse.
// tcell.Screen and litescreen.Screen both have it.
type mouseScreen interface {
	EnableMouse(...tcell.MouseFlags)
}

// mouseLocked handles a mouse event as Opt.Mouse describes. The wheel stops at
// the ends of the list rather than wrapping. A pick returns errEntered.
// Caller must hold f.stateMu.
func (f *finder) mouseLocked(e *tcell.EventMouse, screenHeight, pageSize int) error {
	f.filterLocked()
	s := &f.state
	armed := s.clickArmed
	s.clickArmed = false

	_, row := e.Position()
	y, onItem := f.matchAtLocked(row, screenHeight, pageSize)

	switch {
	case e.Buttons()&(tcell.WheelUp|tcell.WheelDown) != 0:
		step := 1
		if (e.Buttons()&tcell.WheelUp != 0) == f.opt.Reverse {
			step = -1
		}
		if y := s.y + step; y >= 0 && y < len(s.matched) {
			s.y, s.cursorY = y, y%pageSize
		}
	case e.Buttons()&tcell.Button1 != 0 && onItem:
		// The pick waits for the release: closing on the press would leave the
		// release for whatever reads the terminal next.
		s.clickArmed, s.clickID = y == s.y, s.ids[s.matched[y]]
		s.y, s.cursorY = y, y%pageSize
	case e.Buttons()&tcell.Button2 != 0 && onItem && f.multi:
		s.y, s.cursorY = y, y%pageSize
		f.toggleLocked(s.matched[y])
	case e.Buttons() == tcell.ButtonNone && armed && onItem && y == s.y && s.ids[s.matched[y]] == s.clickID:
		return errEntered
	}
	return nil
}

// matchAtLocked returns the index into matched of the item drawn on a screen
// row, if there is one.
// Caller must hold f.stateMu.
func (f *finder) matchAtLocked(row, screenHeight, pageSize int) (int, bool) {
	fromPrompt := row
	if !f.opt.Reverse {
		fromPrompt = screenHeight - 1 - row
	}
	i := fromPrompt - chromeRows(*f.opt)
	y := f.state.y - f.state.cursorY + i
	return y, row >= 0 && row < screenHeight && i >= 0 && i < pageSize && y < len(f.state.matched)
}

// toggleLocked adds the item at position idx to the multi-select, or takes it
// out. An unselectable item is left alone.
// Caller must hold f.stateMu.
func (f *finder) toggleLocked(idx int) {
	if f.unselectableLocked(idx) {
		return
	}
	s := &f.state
	id := s.ids[idx]
	if _, ok := s.selection[id]; ok {
		delete(s.selection, id)
		return
	}
	s.selection[id] = s.selectionIdx
	s.selectionIdx++
}
