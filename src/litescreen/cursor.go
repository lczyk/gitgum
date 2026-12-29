package litescreen

import (
	"fmt"

	"github.com/gdamore/tcell/v2"
)

// cursorStyleSeq selects a cursor shape (DECSCUSR). tcell numbers its styles
// the way the terminal does, with 0 for the terminal's own.
func cursorStyleSeq(cs tcell.CursorStyle) string { return fmt.Sprintf("\x1b[%d q", int(cs)) }

// SetCursorStyle picks the shape of the cursor and whether it blinks. Before
// Init the style is remembered and applied by Init; Fini goes back to the
// terminal's own. Unknown styles are ignored.
func (s *Screen) SetCursorStyle(cs tcell.CursorStyle) {
	if cs < tcell.CursorStyleDefault || cs > tcell.CursorStyleSteadyBar {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cursorStyle == cs {
		return
	}
	s.cursorStyle = cs
	s.writeIfLive(cursorStyleSeq(cs))
}
