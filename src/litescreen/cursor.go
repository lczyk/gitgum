package litescreen

import (
	"fmt"

	"github.com/gdamore/tcell/v2"
)

// cursorStyleSeq selects a cursor shape (DECSCUSR). tcell numbers its styles
// the way the terminal does, with 0 for the terminal's own.
func cursorStyleSeq(cs tcell.CursorStyle) string { return fmt.Sprintf("\x1b[%d q", int(cs)) }

// SetCursorStyle picks the shape of the cursor and whether it blinks. A style
// set before Init or while suspended is applied by Init or Resume. Suspend and
// Fini go back to the terminal's default, which on xterm is a blinking block
// and not what was set before. Unknown styles are ignored.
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
