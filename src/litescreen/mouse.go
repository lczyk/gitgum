package litescreen

import (
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gdamore/tcell/v2"
)

// mouseOff turns every tracking mode off, whichever was on.
const mouseOff = "\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l"

// mouseOn returns the sequence that asks for the events in flags. Mode 1002
// reports all that 1000 does, and 1003 all that 1002 does, so the highest one is
// enough. Mode 1006 picks the encoding with decimal positions, which can go past
// row and column 223.
func mouseOn(flags tcell.MouseFlags) string {
	mode := "1000"
	switch {
	case flags&tcell.MouseMotionEvents != 0:
		mode = "1003"
	case flags&tcell.MouseDragEvents != 0:
		mode = "1002"
	}
	return "\x1b[?" + mode + "h\x1b[?1006h"
}

// EnableMouse asks the terminal for mouse events, which ChannelEvents delivers
// as tcell.EventMouse. MouseButtonEvents reports clicks and the wheel,
// MouseDragEvents adds moves with a button held, and MouseMotionEvents, the
// default without flags, adds all other moves. Before Init the request is
// remembered and applied by Init; Fini turns the mouse off again.
//
// Positions are on the grid. Events outside an inline region are dropped,
// except that a button pressed inside is followed until it is released, at
// positions that can be negative or past the last row.
//
// With the mouse on, selecting text needs shift held, and the wheel no longer
// scrolls the terminal's history.
func (s *Screen) EnableMouse(flags ...tcell.MouseFlags) {
	var all tcell.MouseFlags
	for _, f := range flags {
		all |= f
	}
	if all == 0 {
		all = tcell.MouseMotionEvents
	}
	s.setMouse(all)
}

// DisableMouse stops mouse events.
func (s *Screen) DisableMouse() { s.setMouse(0) }

func (s *Screen) setMouse(flags tcell.MouseFlags) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mouse == flags {
		return
	}
	var seq string
	if s.mouse != 0 {
		seq = mouseOff
	}
	if flags != 0 {
		seq += mouseOn(flags)
	}
	s.mouse = flags
	s.mouseDown, s.mouseHeld = false, false
	s.mouseUsed = s.mouseUsed || flags != 0 && s.live()
	s.writeIfLive(seq)
}

const anyWheel = tcell.WheelUp | tcell.WheelDown | tcell.WheelLeft | tcell.WheelRight

// locateMouse translates an event from terminal to grid coordinates. Returns
// nil when the event is to be dropped: the mouse is off, the terminal is handed
// back, or EnableMouse's rule for an inline region applies.
func (s *Screen) locateMouse(ev *tcell.EventMouse) tcell.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mouse == 0 || !s.live() {
		return nil
	}
	x, y := ev.Position()
	y -= s.yOrigin
	inside := y >= 0 && y < s.fb.height
	wanted := inside || s.mouseHeld
	if ev.Buttons()&anyWheel == 0 {
		down := ev.Buttons() != tcell.ButtonNone
		s.mouseHeld = down && (s.mouseHeld || inside && !s.mouseDown)
		s.mouseDown = down
	}
	if !wanted {
		return nil
	}
	return tcell.NewEventMouse(x, y, ev.Buttons(), ev.Modifiers())
}

// parseMouse reads an SGR mouse report, "CSI < button ; column ; row" and a
// final M, or m when a button was released. params starts after the '<'.
func parseMouse(params string, final byte) tcell.Event {
	fields := strings.Split(params, ";")
	if len(fields) != 3 {
		return nil
	}
	var n [3]int
	for i, f := range fields {
		var err error
		if n[i], err = strconv.Atoi(f); err != nil {
			return nil
		}
	}
	code, x, y := n[0], n[1]-1, n[2]-1
	if code < 0 || code >= 128 || x < 0 || y < 0 {
		return nil
	}

	var mod tcell.ModMask
	if code&4 != 0 {
		mod |= tcell.ModShift
	}
	if code&8 != 0 {
		mod |= tcell.ModAlt
	}
	if code&16 != 0 {
		mod |= tcell.ModCtrl
	}

	// Bit 32 marks a move, which the changed position already shows.
	button, wheel, released := code&3, code&64 != 0, final == 'm'
	var btn tcell.ButtonMask
	switch {
	case wheel && released:
		return nil
	case wheel:
		btn = [4]tcell.ButtonMask{tcell.WheelUp, tcell.WheelDown, tcell.WheelLeft, tcell.WheelRight}[button]
	case !released:
		btn = [4]tcell.ButtonMask{tcell.ButtonPrimary, tcell.ButtonMiddle, tcell.ButtonSecondary, tcell.ButtonNone}[button]
	}
	return tcell.NewEventMouse(x, y, btn, mod)
}

const (
	// discardQuiet is how long the input has to stay silent before the
	// terminal is taken to have seen mouseOff.
	discardQuiet = 20 * time.Millisecond
	discardMax   = 100 * time.Millisecond
)

// discardInput drops what arrives on fd until discardQuiet passes without any,
// but for no longer than discardMax. The next program to read the terminal would
// take late mouse reports for typing. Keys typed meanwhile are dropped too.
func discardInput(fd int) {
	var buf [256]byte
	giveUp := time.Now().Add(discardMax)
	quiet := time.Now().Add(discardQuiet)
	for now := time.Now(); now.Before(quiet) && now.Before(giveUp); now = time.Now() {
		// A signal also ends a wait, so not ready doesn't mean silent.
		if !waitReadable(min(quiet.Sub(now), giveUp.Sub(now)), fd)[0] {
			continue
		}
		// EAGAIN means readLoop got there first.
		if n, err := syscall.Read(fd, buf[:]); n <= 0 && err != syscall.EAGAIN && err != syscall.EINTR {
			return
		}
		quiet = time.Now().Add(discardQuiet)
	}
}
