package litescreen

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
)

// preloaded returns a buffered channel pre-filled with bs. Receivers don't
// block as long as they don't read past len(bs).
func preloaded(bs ...byte) chan byte {
	ch := make(chan byte, max(1, len(bs)))
	for _, b := range bs {
		ch <- b
	}
	return ch
}

func parsed(ev tcell.Event, _ int) tcell.Event { return ev }

func TestControlByteEvent(t *testing.T) {
	tests := []struct {
		name string
		b    byte
		key  tcell.Key
		r    rune
		mod  tcell.ModMask
	}{
		// Ctrl-Space carries no rune in tcell: only the letters do, and the
		// finder inserts whatever rune an unbound key carries.
		{"NUL/Ctrl-Space", 0x00, tcell.KeyCtrlSpace, 0, tcell.ModCtrl},
		{"Ctrl-A", 0x01, tcell.KeyCtrlA, 'a', tcell.ModCtrl},
		{"Ctrl-C", 0x03, tcell.KeyCtrlC, 'c', tcell.ModCtrl},
		{"Ctrl-D", 0x04, tcell.KeyCtrlD, 'd', tcell.ModCtrl},
		{"Backspace", 0x08, tcell.KeyBackspace, 0, tcell.ModNone},
		{"Tab", 0x09, tcell.KeyTab, 0, tcell.ModNone},
		{"Ctrl-J", 0x0a, tcell.KeyCtrlJ, 'j', tcell.ModCtrl},
		{"Ctrl-K", 0x0b, tcell.KeyCtrlK, 'k', tcell.ModCtrl},
		{"Enter", 0x0d, tcell.KeyEnter, 0, tcell.ModNone},
		{"Ctrl-N", 0x0e, tcell.KeyCtrlN, 'n', tcell.ModCtrl},
		{"Ctrl-P", 0x10, tcell.KeyCtrlP, 'p', tcell.ModCtrl},
		{"Ctrl-U", 0x15, tcell.KeyCtrlU, 'u', tcell.ModCtrl},
		{"Ctrl-W", 0x17, tcell.KeyCtrlW, 'w', tcell.ModCtrl},
		{"Ctrl-Z", 0x1a, tcell.KeyCtrlZ, 'z', tcell.ModCtrl},
		{"Esc", 0x1b, tcell.KeyEsc, 0, tcell.ModNone},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := controlByteEvent(tc.b).(*tcell.EventKey)
			assert.Equal(t, ev.Key(), tc.key)
			assert.Equal(t, ev.Rune(), tc.r)
			assert.Equal(t, ev.Modifiers(), tc.mod)
		})
	}
}

func TestParseEvent_Runes(t *testing.T) {
	ev := parseEvent('a', preloaded()).(*tcell.EventKey)
	assert.Equal(t, ev.Key(), tcell.KeyRune)
	assert.Equal(t, ev.Rune(), 'a')

	// 0x7f is Backspace (DEL), not a control byte. tcell.NewEventKey
	// normalizes KeyBackspace2 → KeyBackspace at construction time, so the
	// returned event reports KeyBackspace.
	ev = parseEvent(0x7f, preloaded()).(*tcell.EventKey)
	assert.Equal(t, ev.Key(), tcell.KeyBackspace)
}

func TestParseEvent_CtrlC(t *testing.T) {
	// This is the regression test for the original bug: byte 0x03 must
	// produce KeyCtrlC, not Key(3) (which is KeyETX).
	ev := parseEvent(0x03, preloaded()).(*tcell.EventKey)
	assert.Equal(t, ev.Key(), tcell.KeyCtrlC)
}

func TestParseCSI(t *testing.T) {
	tests := []struct {
		name  string
		bytes []byte // bytes after "ESC ["
		key   tcell.Key
	}{
		{"Up", []byte{'A'}, tcell.KeyUp},
		{"Down", []byte{'B'}, tcell.KeyDown},
		{"Right", []byte{'C'}, tcell.KeyRight},
		{"Left", []byte{'D'}, tcell.KeyLeft},
		{"Home (CSI H)", []byte{'H'}, tcell.KeyHome},
		{"End (CSI F)", []byte{'F'}, tcell.KeyEnd},
		{"Home (CSI 1~)", []byte{'1', '~'}, tcell.KeyHome},
		{"End (CSI 4~)", []byte{'4', '~'}, tcell.KeyEnd},
		{"Insert", []byte{'2', '~'}, tcell.KeyInsert},
		{"Delete", []byte{'3', '~'}, tcell.KeyDelete},
		{"PgUp", []byte{'5', '~'}, tcell.KeyPgUp},
		{"PgDn", []byte{'6', '~'}, tcell.KeyPgDn},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := parsed(parseCSI(preloaded(tc.bytes...)))
			ek, ok := ev.(*tcell.EventKey)
			assert.That(t, ok, "expected *EventKey")
			assert.Equal(t, ek.Key(), tc.key)
		})
	}
}

func TestParseCSI_BackTab(t *testing.T) {
	ev := parsed(parseCSI(preloaded('Z')))
	assert.That(t, ev != nil, "CSI Z should produce backtab event")
	kev := ev.(*tcell.EventKey)
	assert.Equal(t, kev.Key(), tcell.KeyBacktab)
}

func TestParseSS3(t *testing.T) {
	tests := []struct {
		name string
		b    byte
		key  tcell.Key
	}{
		// tmux/emacs emit arrows as SS3 (\x1bO[ABCD]); both forms must work.
		{"Up", 'A', tcell.KeyUp},
		{"Down", 'B', tcell.KeyDown},
		{"Right", 'C', tcell.KeyRight},
		{"Left", 'D', tcell.KeyLeft},
		{"Home", 'H', tcell.KeyHome},
		{"End", 'F', tcell.KeyEnd},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := parsed(parseSS3(preloaded(tc.b)))
			ek := ev.(*tcell.EventKey)
			assert.Equal(t, ek.Key(), tc.key)
		})
	}
	assert.That(t, parsed(parseSS3(preloaded('q'))) == nil, "unknown SS3 final returns nil")
}

// F1-F4 arrive as SS3 P-S in application mode (xterm, vt100 lineage) and as
// CSI P-S in some others; F1-F12 also come as CSI <n>~ with the vt220 numbers.
func TestFunctionKeys(t *testing.T) {
	ss3 := []struct {
		b   byte
		key tcell.Key
	}{
		{'P', tcell.KeyF1}, {'Q', tcell.KeyF2}, {'R', tcell.KeyF3}, {'S', tcell.KeyF4},
	}
	for _, tc := range ss3 {
		ev := parsed(parseSS3(preloaded(tc.b)))
		require.That(t, ev != nil, "SS3 %c", tc.b)
		assert.Equal(t, ev.(*tcell.EventKey).Key(), tc.key)
	}

	csi := []struct {
		params string
		final  byte
		key    tcell.Key
		mod    tcell.ModMask
	}{
		{"", 'P', tcell.KeyF1, tcell.ModNone},
		{"1;5", 'Q', tcell.KeyF2, tcell.ModCtrl},
		{"", 'R', tcell.KeyF3, tcell.ModNone},
		{"1;2", 'S', tcell.KeyF4, tcell.ModShift},
		{"11", '~', tcell.KeyF1, tcell.ModNone},
		{"12", '~', tcell.KeyF2, tcell.ModNone},
		{"13", '~', tcell.KeyF3, tcell.ModNone},
		{"14", '~', tcell.KeyF4, tcell.ModNone},
		{"15", '~', tcell.KeyF5, tcell.ModNone},
		{"17", '~', tcell.KeyF6, tcell.ModNone},
		{"18", '~', tcell.KeyF7, tcell.ModNone},
		{"19", '~', tcell.KeyF8, tcell.ModNone},
		{"20", '~', tcell.KeyF9, tcell.ModNone},
		{"21", '~', tcell.KeyF10, tcell.ModNone},
		{"23", '~', tcell.KeyF11, tcell.ModNone},
		{"24", '~', tcell.KeyF12, tcell.ModNone},
		{"24;3", '~', tcell.KeyF12, tcell.ModAlt},
	}
	for _, tc := range csi {
		t.Run(tc.params+string(tc.final), func(t *testing.T) {
			ev := mapCSI(tc.params, tc.final)
			require.That(t, ev != nil, "expected an event")
			ek := ev.(*tcell.EventKey)
			assert.Equal(t, ek.Key(), tc.key)
			assert.Equal(t, ek.Modifiers(), tc.mod)
		})
	}
	// 16 and 22 are not assigned.
	assert.Nil(t, mapCSI("16", '~'))
	assert.Nil(t, mapCSI("22", '~'))
	// Bracketed paste delimiters are events of their own.
	start, ok := mapCSI("200", '~').(*tcell.EventPaste)
	require.That(t, ok, "CSI 200~ is a paste event")
	assert.That(t, start.Start(), "CSI 200~ opens the paste")
	end, ok := mapCSI("201", '~').(*tcell.EventPaste)
	require.That(t, ok, "CSI 201~ is a paste event")
	assert.That(t, end.End(), "CSI 201~ closes the paste")
	// A cursor-position report ends in R too; it is not F3, not even from
	// row 1 column 1 where it looks like the xterm modifier form.
	assert.Nil(t, mapCSI("24;80", 'R'))
	assert.Nil(t, mapCSI("1;1", 'R'))
}

// TestParseCSI_Malformed makes sure the parser doesn't panic and returns nil
// on the kinds of inputs fzf treats as Invalid: bare CSI introducer, DSR
// response leakage, unrecognised final bytes, etc.
func TestParseCSI_Malformed(t *testing.T) {
	tests := []struct {
		name  string
		bytes []byte // bytes after ESC[
	}{
		{"DSR response (CSI R)", []byte{'1', ';', '1', 'R'}}, // \x1b[1;1R — terminal's reply to \e[6n
		{"Mouse intro (CSI <)", []byte{'<'}},
		{"Unknown final", []byte{'1', 'X'}},
		{"Unknown tilde key", []byte{'9', '9', '~'}},
		{"Non-numeric params", []byte{'a', ';', 'b', '~'}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// All of these should return nil (silently ignored) and not panic.
			ev := parsed(parseCSI(preloaded(tc.bytes...)))
			assert.Nil(t, ev, "expected nil event for malformed CSI")
		})
	}
}

// TestControlByteEvent_RareControls covers the 0x1c-0x1f range. tcell reports
// every control byte that is not Backspace/Tab/Enter/Esc as KeyCtrlSpace plus
// the byte value, so these land on the named Ctrl-\ Ctrl-] Ctrl-^ Ctrl-_ keys
// with no rune, the same as a tcell-backed consumer would see.
func TestControlByteEvent_RareControls(t *testing.T) {
	tests := []struct {
		b   byte
		key tcell.Key
	}{
		{0x1c, tcell.KeyCtrlBackslash},
		{0x1d, tcell.KeyCtrlRightSq},
		{0x1e, tcell.KeyCtrlCarat},
		{0x1f, tcell.KeyCtrlUnderscore},
	}
	for _, tc := range tests {
		ev := controlByteEvent(tc.b).(*tcell.EventKey)
		assert.Equal(t, ev.Key(), tc.key)
		assert.Equal(t, ev.Rune(), rune(0))
		assert.Equal(t, ev.Modifiers(), tcell.ModCtrl)
	}
}

// ESC as a prefix is Alt, as in tcell and every xterm-like terminal: ESC x is
// Alt-x, ESC followed by a control byte is Alt+Ctrl, and ESC ahead of a whole
// sequence puts Alt on that key. Enter, Backspace, Tab and Esc keep their key
// codes under Alt rather than turning into Ctrl-letters.
func TestParseEscape_Alt(t *testing.T) {
	tests := []struct {
		name  string
		bytes []byte
		key   tcell.Key
		r     rune
		mod   tcell.ModMask
	}{
		{"Alt-a", []byte{'a'}, tcell.KeyRune, 'a', tcell.ModAlt},
		{"Alt-A", []byte{'A'}, tcell.KeyRune, 'A', tcell.ModAlt},
		{"Alt-Ctrl-b", []byte{0x02}, tcell.KeyCtrlB, 'b', tcell.ModAlt | tcell.ModCtrl},
		{"Alt-Backspace", []byte{0x7f}, tcell.KeyBackspace, 0, tcell.ModAlt},
		{"Alt-Enter", []byte{0x0d}, tcell.KeyEnter, 0, tcell.ModAlt},
		{"Alt-Tab", []byte{0x09}, tcell.KeyTab, 0, tcell.ModAlt},
		{"Alt-Esc", []byte{0x1b}, tcell.KeyEsc, 0, tcell.ModAlt},
		{"Alt-Up", []byte{0x1b, '[', 'A'}, tcell.KeyUp, 0, tcell.ModAlt},
		{"Alt-Ctrl-Right", []byte{0x1b, '[', '1', ';', '5', 'C'}, tcell.KeyRight, 0, tcell.ModAlt | tcell.ModCtrl},
		{"Alt-e-acute", []byte{0xc3, 0xa9}, tcell.KeyRune, 0xe9, tcell.ModAlt},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev := parseEvent(0x1b, preloaded(tc.bytes...))
			require.That(t, ev != nil, "expected an event")
			ek := ev.(*tcell.EventKey)
			assert.Equal(t, ek.Key(), tc.key)
			assert.Equal(t, ek.Rune(), tc.r)
			assert.Equal(t, ek.Modifiers(), tc.mod)
		})
	}
}

func TestParseUTF8(t *testing.T) {
	// 'あ' (Japanese hiragana) = U+3042 = 0xe3 0x81 0x82
	ev := parsed(parseUTF8(0xe3, preloaded(0x81, 0x82)))
	ek := ev.(*tcell.EventKey)
	assert.Equal(t, ek.Key(), tcell.KeyRune)
	assert.Equal(t, ek.Rune(), 'あ')

	// Bulgarian 'З' = U+0417 = 0xd0 0x97
	ev = parsed(parseUTF8(0xd0, preloaded(0x97)))
	ek = ev.(*tcell.EventKey)
	assert.Equal(t, ek.Rune(), 'З')

	// '🚀' = U+1F680 = 0xf0 0x9f 0x9a 0x80
	ev = parsed(parseUTF8(0xf0, preloaded(0x9f, 0x9a, 0x80)))
	ek = ev.(*tcell.EventKey)
	assert.Equal(t, ek.Rune(), '🚀')
}

func TestParseUTF8_BadLead(t *testing.T) {
	// 0xff isn't a valid UTF-8 lead byte.
	assert.That(t, parsed(parseUTF8(0xff, preloaded())) == nil, "bad lead returns nil")
}

func TestParseEscape_BareEsc(t *testing.T) {
	// No follow-up bytes: parser waits escTimeout, then emits bare Esc.
	start := time.Now()
	ev := parseEvent(0x1b, preloaded())
	elapsed := time.Since(start)

	ek := ev.(*tcell.EventKey)
	assert.Equal(t, ek.Key(), tcell.KeyEsc)
	// Confirm the timeout fired (and isn't absurdly long).
	assert.That(t, elapsed >= escTimeout, "should have waited for timeout")
	assert.That(t, elapsed < 5*escTimeout, "shouldn't be much longer than timeout")
}

func TestParseEscape_CSIArrow(t *testing.T) {
	// Full ESC [ A sequence consumed via parseEvent.
	ch := preloaded('[', 'A')
	ev := parseEvent(0x1b, ch).(*tcell.EventKey)
	assert.Equal(t, ev.Key(), tcell.KeyUp)
}

func TestCellEqual(t *testing.T) {
	a := liteCell{mainc: 'x', style: tcell.StyleDefault}
	b := liteCell{mainc: 'x', style: tcell.StyleDefault}
	assert.That(t, cellEqual(a, b), "identical cells equal")

	b.mainc = 'y'
	assert.That(t, !cellEqual(a, b), "different rune unequal")

	b = liteCell{mainc: 'x', style: tcell.StyleDefault.Bold(true)}
	assert.That(t, !cellEqual(a, b), "different style unequal")

	a = liteCell{mainc: 'x', combc: []rune{0x301}}
	b = liteCell{mainc: 'x', combc: []rune{0x301}}
	assert.That(t, cellEqual(a, b), "matching combining marks equal")

	b.combc = []rune{0x302}
	assert.That(t, !cellEqual(a, b), "different combining marks unequal")
}

// --- framebuf tests --------------------------------------------------------
//
// Lock the rendering compositor's behavior. These exercise the diff-and-emit
// logic that previously lived inline in Screen.Show, hidden behind the
// /dev/tty plumbing.

func TestFramebuf_FirstFlushEmitsBlanks(t *testing.T) {
	// 3x2 buffer, no SetContent calls. First flush should still emit every
	// cell as a space because front is sentinel-initialized.
	fb := newFramebuf(3, 2)
	out := string(fb.flush(0, 0, 0, false))
	// 3*2 = 6 cells, all spaces. Cursor stays hidden (cursorVisible=false).
	spaces := strings.Count(out, " ")
	assert.Equal(t, spaces, 6)
	assert.That(t, !strings.Contains(out, "\x1b[?25h"), "cursor must stay hidden when !cursorVisible")
}

func TestFramebuf_NoChangeNoOutput(t *testing.T) {
	// Second flush with no SetContent calls has nothing to say: no cell
	// changed and the cursor is already where the frame wants it, so not even
	// the framing goes out. Emitting the framing anyway would toggle the
	// cursor off and on, which at redraw rates is a visible blink.
	fb := newFramebuf(3, 2)
	_ = fb.flush(0, 0, 0, false)
	out := string(fb.flush(0, 0, 0, false))
	assert.Equal(t, out, "")
}

func TestFramebuf_SetContentEmitsCell(t *testing.T) {
	fb := newFramebuf(5, 1)
	_ = fb.flush(0, 0, 0, false) // sync front

	fb.set(2, 0, liteCell{mainc: 'X'})
	out := string(fb.flush(0, 0, 0, false))
	// Should reposition to row 1, col 3 (1-indexed) and emit 'X'.
	assert.ContainsString(t, out, "\x1b[1;3H", "expected cursor move to (1,3); got %q", out)
	assert.ContainsString(t, out, "X", "expected 'X' in output; got %q", out)
}

func TestFramebuf_OutOfRangeIgnored(t *testing.T) {
	fb := newFramebuf(3, 2)
	// Should not panic.
	fb.set(-1, 0, liteCell{mainc: 'X'})
	fb.set(0, -1, liteCell{mainc: 'X'})
	fb.set(99, 0, liteCell{mainc: 'X'})
	fb.set(0, 99, liteCell{mainc: 'X'})
}

func TestFramebuf_StyleTransition(t *testing.T) {
	fb := newFramebuf(4, 1)
	_ = fb.flush(0, 0, 0, false)

	fb.set(0, 0, liteCell{mainc: 'A', style: tcell.StyleDefault.Bold(true)})
	fb.set(1, 0, liteCell{mainc: 'B', style: tcell.StyleDefault.Bold(true)})
	fb.set(2, 0, liteCell{mainc: 'C', style: tcell.StyleDefault}) // style change
	out := string(fb.flush(0, 0, 0, false))

	// Bold SGR appears (it's `\x1b[1m`).
	assert.ContainsString(t, out, "\x1b[1m", "expected bold SGR; got %q", out)
	// Style reset between bold and default appears at least twice (initial + change).
	resets := strings.Count(out, "\x1b[m")
	assert.That(t, resets >= 2, "expected ≥2 SGR resets, got %d in %q", resets, out)
}

func TestFramebuf_WideRunePhantomSlot(t *testing.T) {
	// Wide runes occupy two cells. After drawing a wide rune at x=0, the
	// next flush with no changes should NOT re-emit the phantom at x=1.
	fb := newFramebuf(4, 1)
	_ = fb.flush(0, 0, 0, false)

	fb.set(0, 0, liteCell{mainc: '日'}) // width 2
	out1 := string(fb.flush(0, 0, 0, false))
	assert.That(t, strings.Contains(out1, "日"), "wide rune should be emitted")

	// Second flush, nothing changed. Should not contain another '日' or
	// reposition the cursor over the phantom slot.
	out2 := string(fb.flush(0, 0, 0, false))
	assert.That(t, !strings.Contains(out2, "日"), "wide rune should not re-emit on no-change flush; got %q", out2)
}

func TestFramebuf_CursorVisibility(t *testing.T) {
	fb := newFramebuf(3, 1)
	out := string(fb.flush(0, 2, 0, true))
	assert.ContainsString(t, out, "\x1b[?25h", "cursor-show expected when visible; got %q", out)
	assert.ContainsString(t, out, "\x1b[1;3H", "expected cursor positioned at 1;3; got %q", out)

	out = string(fb.flush(0, 0, 0, false))
	assert.That(t, !strings.Contains(out, "\x1b[?25h"), "no cursor-show when invisible")
}

func TestFramebuf_Clear(t *testing.T) {
	fb := newFramebuf(3, 1)
	_ = fb.flush(0, 0, 0, false)
	fb.set(0, 0, liteCell{mainc: 'X'})
	_ = fb.flush(0, 0, 0, false)

	// After clear, the next flush should overwrite 'X' with a space.
	fb.clear()
	out := string(fb.flush(0, 0, 0, false))
	// Cursor should have moved to col 1 to overwrite 'X'.
	assert.ContainsString(t, out, "\x1b[1;1H", "expected cursor move to (1,1) after clear; got %q", out)
}

func TestFramebuf_Resize(t *testing.T) {
	fb := newFramebuf(3, 2)
	_ = fb.flush(0, 0, 0, false)
	fb.set(0, 0, liteCell{mainc: 'X'})
	_ = fb.flush(0, 0, 0, false)

	// resize wipes both buffers; next flush re-emits everything as blanks.
	fb.resize(5, 1)
	assert.Equal(t, fb.width, 5)
	assert.Equal(t, fb.height, 1)
	out := string(fb.flush(0, 0, 0, false))
	// After resize, front is sentinel; back is blanks; flush emits 5 spaces.
	assert.Equal(t, strings.Count(out, " "), 5)
}

// --- frame framing and the empty-frame short-circuit -----------------------

func TestFramebuf_FrameIsWrappedInSynchronizedUpdate(t *testing.T) {
	fb := newFramebuf(3, 1)
	out := string(fb.flush(0, 0, 0, false))
	assert.That(t, strings.HasPrefix(out, "\x1b[?2026h"), "frame must open with BSU; got %q", out)
	assert.That(t, strings.HasSuffix(out, "\x1b[?2026l"), "frame must close with ESU; got %q", out)
	// Exactly one of each: a nested or unbalanced BSU leaves the terminal
	// holding the frame until its own timeout fires.
	assert.Equal(t, strings.Count(out, "\x1b[?2026h"), 1)
	assert.Equal(t, strings.Count(out, "\x1b[?2026l"), 1)
}

func TestFramebuf_CursorMoveAloneEmitsFrame(t *testing.T) {
	// No cell changes, but the cursor moved: the frame still has to go out,
	// otherwise the caret sits at the previous position.
	fb := newFramebuf(5, 1)
	_ = fb.flush(0, 0, 0, true)

	out := string(fb.flush(0, 3, 0, true))
	assert.ContainsString(t, out, "\x1b[1;4H", "expected reposition to col 4; got %q", out)
	assert.ContainsString(t, out, "\x1b[?25h", "expected cursor-show; got %q", out)
}

func TestFramebuf_VisibleCursorUnchangedEmitsNothing(t *testing.T) {
	fb := newFramebuf(5, 1)
	_ = fb.flush(0, 3, 0, true)
	assert.Equal(t, string(fb.flush(0, 3, 0, true)), "")
}

func TestFramebuf_CursorVisibilityToggleEmitsFrame(t *testing.T) {
	// Hiding a visible cursor changes nothing about the cells, but the frame
	// must still carry the ?25l that hides it.
	fb := newFramebuf(5, 1)
	_ = fb.flush(0, 3, 0, true)

	out := string(fb.flush(0, 3, 0, false))
	assert.ContainsString(t, out, "\x1b[?25l", "expected cursor-hide; got %q", out)
	assert.That(t, !strings.Contains(out, "\x1b[?25h"), "must not re-show a hidden cursor; got %q", out)
}

func TestFramebuf_InvalidateReemitsEverything(t *testing.T) {
	fb := newFramebuf(3, 1)
	fb.set(0, 0, liteCell{mainc: 'X'})
	_ = fb.flush(0, 1, 0, true)
	// Steady state: nothing to emit.
	assert.Equal(t, string(fb.flush(0, 1, 0, true)), "")

	fb.invalidate()
	out := string(fb.flush(0, 1, 0, true))
	assert.ContainsString(t, out, "X", "invalidate must force the cell out again; got %q", out)
	assert.ContainsString(t, out, "\x1b[?25h", "invalidate must force the cursor out again; got %q", out)
}

// --- height resolution -----------------------------------------------------

func TestResolveHeight(t *testing.T) {
	tests := []struct {
		name     string
		h        int
		termH    int
		wantRows int
		wantFull bool
	}{
		{"0 → fullscreen", 0, 24, 24, true},
		{"absolute fits", 10, 24, 10, false},
		{"absolute equals → full", 24, 24, 24, true},
		{"absolute exceeds → full", 100, 24, 24, true},
		{"negative", -2, 24, 22, false},
		{"negative leaves 1", -23, 24, 1, false},
		{"negative cap at 1", -100, 24, 1, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rows, full := resolveHeight(tt.h, tt.termH)
			assert.Equal(t, rows, tt.wantRows)
			assert.Equal(t, full, tt.wantFull)
		})
	}
}

// stubHooks builds a hooks struct that doesn't touch /dev/tty or signals.
// getSize returns a fixed size; restore/closeIO/notify*/raise are no-ops.
// Tests that need to verify cleanup ran can pass a *bool for restoreCalled.
func stubHooks(termW, termH int, restoreCalled *bool, raised *os.Signal) hooks {
	return hooks{
		enterRaw: func() (func(), error) {
			return func() {
				if restoreCalled != nil {
					*restoreCalled = true
				}
			}, nil
		},
		getSize:      func() (int, int) { return termW, termH },
		queryCursor:  func() (int, int, []byte) { return 0, 0, nil },
		discardInput: func() {},
		closeIO:      func() {},
		notifyWinch:  func(chan<- os.Signal) {},
		notifySig:    func(chan<- os.Signal) {},
		stopSignal:   func(chan<- os.Signal) {},
		raiseSignal: func(sig os.Signal) {
			if raised != nil {
				*raised = sig
			}
		},
	}
}

// newTestScreen builds a Screen wired up with stubHooks + bytes.Buffer for
// out + the given input reader. The buffer is returned so tests can assert
// on the output byte stream.
func newTestScreen(height, termW, termH int, in io.Reader) (*Screen, *bytes.Buffer, *bool) {
	var out bytes.Buffer
	var restoreCalled bool
	s := &Screen{
		hooks:  stubHooks(termW, termH, &restoreCalled, nil),
		in:     in,
		out:    &out,
		height: height,
	}
	return s, &out, &restoreCalled
}

func TestScreen_InitFini_Inline(t *testing.T) {
	s, out, restoreCalled := newTestScreen(5, 80, 24, strings.NewReader(""))

	err := s.Init()
	require.NoError(t, err)
	got := out.String()
	assert.ContainsString(t, got, "\x1b[?25l", "init hides cursor")
	assert.ContainsString(t, got, "\x1b[20;1H\x1b[J", "init clears region at row 20")
	assert.Equal(t, s.yOrigin, 19)
	assert.Equal(t, s.fb.height, 5)
	assert.That(t, !*restoreCalled, "restore must not run before Fini")

	out.Reset()
	s.Fini()
	final := out.String()
	assert.ContainsString(t, final, "\x1b[20;1H\x1b[J", "fini clears region")
	assert.ContainsString(t, final, "\x1b[?25h", "fini shows cursor")
	assert.That(t, *restoreCalled, "fini must restore raw mode")
}

func TestScreen_InitFini_Fullscreen(t *testing.T) {
	s, out, restoreCalled := newTestScreen(0, 80, 24, strings.NewReader(""))

	require.NoError(t, s.Init())
	got := out.String()
	assert.ContainsString(t, got, "\x1b[?1049h", "fullscreen enters alt-screen")
	assert.Equal(t, s.yOrigin, 0)

	out.Reset()
	s.Fini()
	final := out.String()
	assert.ContainsString(t, final, "\x1b[?1049l", "fullscreen exits alt-screen on Fini")
	assert.That(t, *restoreCalled, "fini restores raw mode")
}

func TestScreen_HandleResize_Narrow(t *testing.T) {
	s, out, _ := newTestScreen(5, 100, 24, strings.NewReader(""))
	require.NoError(t, s.Init())

	// Simulate terminal narrowing: swap getSize to report new width.
	s.getSize = func() (int, int) { return 60, 24 }
	out.Reset()

	w, rows := s.handleResize()
	assert.Equal(t, w, 60)
	assert.Equal(t, rows, 5)
	got := out.String()
	assert.ContainsString(t, got, "\x1b[2J", "narrow triggers full-clear")

	s.Fini()
}

// A SIGWINCH can land between cleanup restoring the terminal and ChannelEvents
// noticing it should stop. Redrawing the region then would scribble over
// whatever the shell has started printing, so a resize after teardown must be
// inert and report the size the region had.
func TestScreen_HandleResizeAfterFiniIsInert(t *testing.T) {
	s, out, _ := newTestScreen(5, 100, 24, strings.NewReader(""))
	require.NoError(t, s.Init())
	s.Fini()

	s.getSize = func() (int, int) { return 60, 24 }
	out.Reset()

	w, rows := s.handleResize()
	assert.Equal(t, out.String(), "")
	assert.Equal(t, w, 100)
	assert.Equal(t, rows, 5)
}

// TestScreen_Fini_StopsReadLoop is the regression guard for the bug where
// PICK1's readLoop goroutine sat stranded in syscall.Read on the closed
// /dev/tty fd after Fini, then stole DSR responses (and other input) from
// the next picker that opened /dev/tty. Symptom in production: second
// picker's queryCursorPos timed out -> fell back to bottom-anchor.
//
// Uses os.Pipe so s.in is a real *os.File and readLoop hits the production
// SetNonblock + EAGAIN-poll + quit-channel path. Fini must signal quit and
// wait for the goroutine to exit before returning.
func TestScreen_Fini_StopsReadLoop(t *testing.T) {
	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	defer pr.Close()
	defer pw.Close()

	var out bytes.Buffer
	s := &Screen{
		hooks:  stubHooks(80, 24, nil, nil),
		in:     pr,
		out:    &out,
		height: 5,
	}

	require.NoError(t, s.Init())

	eventsCh := make(chan tcell.Event, 16)
	go s.ChannelEvents(eventsCh, nil)

	// Let ChannelEvents start its readLoop and reach the polling syscall.Read.
	time.Sleep(20 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		s.Fini()
		close(done)
	}()

	select {
	case <-done:
		// Good — Fini returned, meaning quit was honoured and the goroutine
		// exited (readWG.Wait completed).
	case <-time.After(2 * time.Second):
		t.Fatal("Fini deadlocked — readLoop didn't exit on quit (stranded reader regression)")
	}
}

// fakeInputSource lets tests drive readLoop's polling path without a real
// fd. Each call to read returns either bytes from a queue or errNoData,
// alternating, until quit closes via the channel.
type fakeInputSource struct {
	bytes      [][]byte
	idx        int
	setupErr   error
	teardownN  int
	readCalled int
}

func (f *fakeInputSource) setup() error { return f.setupErr }
func (f *fakeInputSource) teardown()    { f.teardownN++ }
func (f *fakeInputSource) read(buf []byte) (int, error) {
	f.readCalled++
	if f.idx >= len(f.bytes) {
		return 0, errNoData
	}
	chunk := f.bytes[f.idx]
	f.idx++
	n := copy(buf, chunk)
	return n, nil
}

// TestReadLoop_PollsOnNoData verifies that readLoop honours the inputSource
// contract: bytes are forwarded, errNoData triggers a poll-sleep instead
// of exit, and quit closes the loop cleanly. Exercises the production
// polling path through a fake inputSource — no real fd needed.
//
// Pairs with TestScreen_ReadLoop_ForwardsBytes, the integration counterpart
// that runs the same byte-forwarding scenario through real *os.File +
// fdInput + raw syscall.Read. This fake-based test is faster and isolates
// the abstraction; the integration test catches issues that only surface
// against the real syscall path.
func TestReadLoop_PollsOnNoData(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	fake := &fakeInputSource{bytes: [][]byte{{'a'}, {'b'}}}
	s.input = fake

	require.NoError(t, s.Init())

	got := make([]byte, 0, 2)
	for range 2 {
		select {
		case b := <-s.bytesCh:
			got = append(got, b)
		case <-time.After(time.Second):
			s.Fini()
			t.Fatalf("timed out waiting for byte after %d", len(got))
		}
	}
	assert.Equal(t, string(got), "ab")
	// Stop readLoop before inspecting the counter — Fini's wait on readDone
	// gives us the happens-before so the test's read of fake.readCalled
	// doesn't race with the goroutine's writes.
	s.Fini()
	assert.That(t, fake.readCalled > len(fake.bytes),
		"expected polling past queued bytes; readCalled=%d", fake.readCalled)
}

// TestReadLoop_SetupErrorExits guards the contract that a failed setup
// short-circuits readLoop and lets Fini wait complete cleanly.
func TestReadLoop_SetupErrorExits(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	fake := &fakeInputSource{setupErr: errors.New("boom")}
	s.input = fake

	require.NoError(t, s.Init())

	done := make(chan struct{})
	go func() { s.Fini(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Fini blocked when setup errored")
	}
	// teardown must NOT run if setup failed.
	assert.Equal(t, fake.teardownN, 0)
}

// TestReadLoop_TeardownOnQuit guards that the inputSource is properly torn
// down when readLoop exits via quit (not just via natural EOF). Without
// this, a long-lived inputSource (e.g. fdInput holding O_NONBLOCK on a
// real fd) would leak its setup state across pickers.
func TestReadLoop_TeardownOnQuit(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	fake := &fakeInputSource{} // empty bytes → always errNoData
	s.input = fake

	require.NoError(t, s.Init())
	s.Fini()

	assert.Equal(t, fake.teardownN, 1)
}

// TestReadLoop_ErrorExits guards that any error other than errNoData
// terminates the loop. Without this, an inputSource returning a "real"
// error (e.g. EBADF after fd close) would be treated as transient and the
// loop would spin forever.
func TestReadLoop_ErrorExits(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	fake := &erroringInputSource{err: errors.New("permanent failure")}
	s.input = fake

	require.NoError(t, s.Init())

	// readDone must close on its own (via readLoop's deferred close), not
	// because Fini signaled quit. We give it a generous window and Fini
	// only as cleanup.
	select {
	case <-s.readDone:
		// Good — readLoop exited on the error.
	case <-time.After(time.Second):
		s.Fini()
		t.Fatal("readLoop did not exit on persistent read error")
	}
	s.Fini()
}

type erroringInputSource struct {
	err error
}

func (e *erroringInputSource) setup() error                 { return nil }
func (e *erroringInputSource) teardown()                    {}
func (e *erroringInputSource) read(buf []byte) (int, error) { return 0, e.err }

// TestInputFor_Dispatch documents the factory contract: *os.File goes to
// fdInput, anything else to readerInput. Important because production
// silently relies on this dispatch — a regression here means /dev/tty
// would lose its nonblocking-poll guarantee.
func TestInputFor_Dispatch(t *testing.T) {
	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	defer pr.Close()
	defer pw.Close()

	_, isFD := inputFor(pr).(*fdInput)
	assert.That(t, isFD, "expected *os.File → fdInput")

	_, isReader := inputFor(strings.NewReader("")).(*readerInput)
	assert.That(t, isReader, "expected non-file Reader → readerInput")
}

// TestScreen_Fini_Idempotent guards the finiOnce wrapper. Without it, a
// second Fini would double-close s.winch / s.sigCh / s.quit and panic.
func TestScreen_Fini_Idempotent(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	require.NoError(t, s.Init())

	s.Fini()
	// Second call must not panic on double-close of channels.
	s.Fini()
}

// TestScreen_ReadLoop_ForwardsBytes verifies the SetNonblock + poll path
// still delivers input bytes correctly to ChannelEvents — the cancellation
// fix mustn't break the happy path.
//
// Pairs with TestReadLoop_PollsOnNoData, which covers the same byte-
// forwarding contract through a fakeInputSource. This test is kept
// alongside it because it exercises the real *os.File → fdInput → raw
// syscall.Read path end-to-end (via os.Pipe); the fake test cannot.
// Together they catch regressions in either the abstraction or the
// production wiring.
func TestScreen_ReadLoop_ForwardsBytes(t *testing.T) {
	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	defer pr.Close()

	var out bytes.Buffer
	s := &Screen{
		hooks:  stubHooks(80, 24, nil, nil),
		in:     pr,
		out:    &out,
		height: 5,
	}
	require.NoError(t, s.Init())

	eventsCh := make(chan tcell.Event, 16)
	go s.ChannelEvents(eventsCh, nil)

	_, err = pw.Write([]byte("a"))
	require.NoError(t, err)

	select {
	case ev := <-eventsCh:
		ke, ok := ev.(*tcell.EventKey)
		assert.That(t, ok, "expected EventKey, got %T", ev)
		assert.Equal(t, ke.Rune(), 'a')
	case <-time.After(time.Second):
		t.Fatal("readLoop didn't forward byte through ChannelEvents")
	}

	pw.Close()
	s.Fini()
}

// --- init/fini/resize byte sequences ---------------------------------------
//
// These exercise the pure byte composition extracted from Init/Fini/
// handleResize so the actual emission can be verified without /dev/tty,
// raw mode, or signal handlers.

func TestInitSequence_Fullscreen(t *testing.T) {
	out, yOrigin, fb, _ := initSequence(0, 80, 24, 0, 0)
	got := string(out)
	assert.Equal(t, yOrigin, 0)
	assert.Equal(t, fb.width, 80)
	assert.Equal(t, fb.height, 24)
	assert.ContainsString(t, got, "\x1b[?1049h", "expected smcup; got %q", got)
	assert.ContainsString(t, got, "\x1b[2J", "expected screen clear; got %q", got)
	assert.ContainsString(t, got, "\x1b[H", "expected cursor home; got %q", got)
	assert.ContainsString(t, got, "\x1b[?25l", "expected hide cursor; got %q", got)
}

func TestInitSequence_Inline(t *testing.T) {
	out, yOrigin, fb, _ := initSequence(5, 80, 24, 0, 0)
	got := string(out)
	assert.Equal(t, yOrigin, 19) // 24-5
	assert.Equal(t, fb.width, 80)
	assert.Equal(t, fb.height, 5)
	assert.Equal(t, strings.Count(got, "\n"), 4) // rows-1 newlines
	assert.ContainsString(t, got, "\x1b[?25l", "expected hide cursor; got %q", got)
	assert.ContainsString(t, got, "\x1b[20;1H\x1b[J", "expected region clear at row 20; got %q", got)
	// Inline must NOT enter alt-screen — that would clobber prior output.
	assert.That(t, !strings.Contains(got, "\x1b[?1049h"), "inline must not enter alt-screen")
}

func TestInitSequence_NegativeHeight(t *testing.T) {
	out, yOrigin, fb, _ := initSequence(-2, 80, 24, 0, 0)
	got := string(out)
	assert.Equal(t, fb.height, 22) // termH + height = 24 + (-2)
	assert.Equal(t, yOrigin, 2)    // termH - rows = 24 - 22
	assert.ContainsString(t, got, "\x1b[3;1H\x1b[J", "expected region clear at row 3; got %q", got)
}

func TestFiniSequence(t *testing.T) {
	full := string(finiSequence(true, 0))
	assert.ContainsString(t, full, "\x1b[?1049l", "fullscreen fini emits rmcup; got %q", full)
	assert.ContainsString(t, full, "\x1b[?25h", "fullscreen fini shows cursor; got %q", full)

	inline := string(finiSequence(false, 19))
	assert.ContainsString(t, inline, "\x1b[20;1H\x1b[J", "inline fini clears region at yOrigin+1; got %q", inline)
	assert.ContainsString(t, inline, "\x1b[?25h", "inline fini shows cursor; got %q", inline)
	// Inline must NOT leave alt-screen — we never entered it.
	assert.That(t, !strings.Contains(inline, "\x1b[?1049l"), "inline fini must not emit rmcup")

	// Both lead with ESU: handing the terminal back inside a synchronized
	// update would leave the display frozen until its BSU timeout fires.
	assert.That(t, strings.HasPrefix(full, "\x1b[?2026l"), "fullscreen fini must open with ESU; got %q", full)
	assert.That(t, strings.HasPrefix(inline, "\x1b[?2026l"), "inline fini must open with ESU; got %q", inline)
}

func TestResizeSequence_Fullscreen(t *testing.T) {
	out, yOrigin, rows := resizeSequence(0, 100, 30, 80, 0, true)
	got := string(out)
	assert.Equal(t, yOrigin, 0)
	assert.Equal(t, rows, 30)
	assert.ContainsString(t, got, "\x1b[2J", "fullscreen resize clears screen")
	assert.ContainsString(t, got, "\x1b[H", "fullscreen resize homes cursor")
}

func TestResizeSequence_InlineExpand(t *testing.T) {
	// width grew (60 → 80). No \x1b[2J — preserve content above.
	out, yOrigin, rows := resizeSequence(5, 80, 24, 60, 19, false)
	got := string(out)
	assert.Equal(t, yOrigin, 19)
	assert.Equal(t, rows, 5)
	assert.That(t, !strings.Contains(got, "\x1b[2J"), "expand must not full-clear")
	assert.ContainsString(t, got, "\x1b[20;1H\x1b[J", "expand clears region")
}

func TestResizeSequence_InlineNarrow(t *testing.T) {
	// width shrank (100 → 60) → wipe viewport.
	out, yOrigin, rows := resizeSequence(5, 60, 24, 100, 19, false)
	got := string(out)
	assert.Equal(t, yOrigin, 19)
	assert.Equal(t, rows, 5)
	assert.ContainsString(t, got, "\x1b[2J", "narrow must full-clear viewport")
	assert.ContainsString(t, got, "\x1b[20;1H\x1b[J", "narrow also clears region")
}

func TestResizeSequence_InlineSameWidth(t *testing.T) {
	// Width unchanged (80 == 80) → minimal clear.
	out, yOrigin, rows := resizeSequence(5, 80, 24, 80, 19, false)
	got := string(out)
	assert.Equal(t, yOrigin, 19)
	assert.Equal(t, rows, 5)
	assert.That(t, !strings.Contains(got, "\x1b[2J"), "same-width must not full-clear")
}

// TestInitSequence_InlineMidScreenAnchor pins the cursor-anchored layout used
// when DSR reports a row with room below it. Regression guard: the picker
// must render starting at cursorRow, not at termH-rows (legacy bottom anchor).
func TestInitSequence_InlineMidScreenAnchor(t *testing.T) {
	// 20-row terminal, picker height 3, cursor on row 6: region rows 6–8.
	out, yOrigin, fb, _ := initSequence(3, 211, 20, 6, 1)
	got := string(out)
	assert.Equal(t, yOrigin, 5) // 0-indexed: row 6 in 1-indexed
	assert.Equal(t, fb.height, 3)
	assert.Equal(t, strings.Count(got, "\n"), 2) // rows-1 newlines, no extra
	assert.ContainsString(t, got, "\x1b[6;1H\x1b[J",
		"expected region clear anchored at cursorRow=6; got %q", got)
	// Bottom-anchored fallback would have positioned at row 18 (termH-rows+1).
	assert.That(t, !strings.Contains(got, "\x1b[18;1H"),
		"must not bottom-anchor when room below cursor exists; got %q", got)
}

// TestInitSequence_InlineCursorBottomAnchored covers the case where there's
// no room below the cursor: the picker scrolls and sticks to the terminal
// bottom, matching pre-DSR behavior.
func TestInitSequence_InlineCursorBottomAnchored(t *testing.T) {
	// Cursor at row 20 (bottom): 3 rows can't fit below; clamp to bottom.
	out, yOrigin, _, _ := initSequence(3, 80, 20, 20, 1)
	got := string(out)
	assert.Equal(t, yOrigin, 17) // termH-rows = 20-3
	assert.ContainsString(t, got, "\x1b[18;1H\x1b[J",
		"expected region clear at row 18 (bottom anchor); got %q", got)
}

// TestInitSequence_InlineCursorRowZero covers the DSR-failed fallback: when
// the cursor row is unknown, we anchor at the bottom (legacy behavior).
func TestInitSequence_InlineCursorRowZero(t *testing.T) {
	out, yOrigin, _, _ := initSequence(5, 80, 24, 0, 0)
	got := string(out)
	assert.Equal(t, yOrigin, 19)
	assert.ContainsString(t, got, "\x1b[20;1H\x1b[J",
		"expected bottom anchor on unknown cursorRow; got %q", got)
}

// TestResizeSequence_PreservesMidScreenAnchor is the regression guard for the
// bug where a spurious SIGWINCH yanked the picker to the bottom: the resize
// must keep the previous yOrigin when it still fits the new terminal size.
func TestResizeSequence_PreservesMidScreenAnchor(t *testing.T) {
	// Picker was anchored at row 6 (yOrigin=5) with height 3; SIGWINCH fires
	// with the same dimensions. yOrigin must stay at 5, not jump to 17.
	_, yOrigin, rows := resizeSequence(3, 211, 20, 211, 5, false)
	assert.Equal(t, yOrigin, 5)
	assert.Equal(t, rows, 3)
}

// TestResizeSequence_FallsBackWhenAnchorOverflows covers a real shrink: the
// previous yOrigin no longer fits, so we fall back to the bottom anchor.
func TestResizeSequence_FallsBackWhenAnchorOverflows(t *testing.T) {
	// Picker anchored at yOrigin=15 with height 5; terminal shrinks from
	// 24 rows to 18. yOrigin+rows = 20 > 18 → clamp to termH-rows = 13.
	_, yOrigin, rows := resizeSequence(5, 80, 18, 80, 15, false)
	assert.Equal(t, yOrigin, 13)
	assert.Equal(t, rows, 5)
}

// --- framebuf yOrigin ------------------------------------------------------

func TestFramebuf_FlushWithYOrigin(t *testing.T) {
	// In inline mode the framebuf row 0 maps to absolute terminal row
	// yOrigin. Cell at (0,0) with yOrigin=20 must emit cursor positioning
	// to row 21 (1-indexed).
	fb := newFramebuf(3, 1)
	_ = fb.flush(20, 0, 0, false) // sync front

	fb.set(0, 0, liteCell{mainc: 'X'})
	out := string(fb.flush(20, 0, 0, false))
	assert.ContainsString(t, out, "\x1b[21;1H", "expected cursor at row 21; got %q", out)
}

func TestUTF8ContinuationCount(t *testing.T) {
	tests := []struct {
		b    byte
		want int
	}{
		{0x7f, 0}, // 1-byte ASCII (no continuation needed; lead invalid for multibyte)
		{0xc2, 1}, // 2-byte lead
		{0xe3, 2}, // 3-byte lead
		{0xf0, 3}, // 4-byte lead
		{0xff, 0}, // invalid
		{0x80, 0}, // continuation byte, not a lead
	}
	for _, tc := range tests {
		assert.Equal(t, utf8ContinuationCount(tc.b), tc.want)
	}
}

// splitCPR must pull the cursor position out of the terminal's reply and hand back
// everything else as type-ahead -- including bytes interleaved with the reply --
// while dropping the reply itself (a user can't type a raw CPR).
func TestSplitCPR(t *testing.T) {
	tests := []struct {
		name     string
		in       string
		wantRow  int
		wantCol  int
		wantRest string
	}{
		{"plain reply", "\x1b[24;1R", 24, 1, ""},
		{"multi-digit row", "\x1b[120;40R", 120, 40, ""},
		{"type-ahead around reply", "he\x1b[24;1Rllo", 24, 1, "hello"},
		{"type-ahead, no reply", "hello", 0, 0, "hello"},
		{"arrow key preserved", "\x1b[A", 0, 0, "\x1b[A"},
		{"bare esc preserved", "\x1b", 0, 0, "\x1b"},
		{"unfinished reply preserved", "\x1b[24;1", 0, 0, "\x1b[24;1"},
		{"last reply wins", "\x1b[5;7R\x1b[9;3R", 9, 3, ""},
		{"empty", "", 0, 0, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			row, col, rest := splitCPR([]byte(tt.in))
			assert.Equal(t, row, tt.wantRow)
			assert.Equal(t, col, tt.wantCol)
			assert.Equal(t, string(rest), tt.wantRest)
		})
	}
}

// Type-ahead captured by queryCursor at Init (keystrokes typed before the picker
// was ready) must be replayed ahead of live input, not dropped -- the fix for
// lost leading characters. "he" comes from queryCursor, "llo" from the input.
func TestReadLoop_ReplaysPendingTypeAhead(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	s.queryCursor = func() (int, int, []byte) { return 0, 0, []byte("he") }
	fake := &fakeInputSource{bytes: [][]byte{{'l', 'l', 'o'}}}
	s.input = fake

	require.NoError(t, s.Init())

	got := make([]byte, 0, 5)
	for range 5 {
		select {
		case b := <-s.bytesCh:
			got = append(got, b)
		case <-time.After(time.Second):
			s.Fini()
			t.Fatalf("timed out after %d bytes: %q", len(got), got)
		}
	}
	assert.Equal(t, string(got), "hello")
	s.Fini()
}

// --- lifecycle ordering -----------------------------------------------------

// Fini on a screen that was never initialised has nothing to restore. Without
// a guard it emitted the inline cleanup for a region at row 1 -- clearing the
// caller's visible terminal -- and called a nil restore.
func TestScreen_FiniBeforeInitIsInert(t *testing.T) {
	s, out, restoreCalled := newTestScreen(5, 80, 24, strings.NewReader(""))
	s.Fini()
	assert.Equal(t, out.String(), "")
	assert.That(t, !*restoreCalled, "nothing to restore before Init")
}

// A second Init would re-enter raw mode, start another readLoop and register
// the signal channels twice, with only one Fini to undo it all.
func TestScreen_InitTwiceIsRejected(t *testing.T) {
	s, out, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	require.NoError(t, s.Init())
	out.Reset()
	defer s.Fini()

	err := s.Init()
	assert.Error(t, err, assert.AnyError)
	assert.Equal(t, out.String(), "", "a rejected Init must not touch the terminal")
}

// Init after Fini is the same mistake in the other order: the fds are closed.
func TestScreen_InitAfterFiniIsRejected(t *testing.T) {
	s, _, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	require.NoError(t, s.Init())
	s.Fini()
	assert.Error(t, s.Init(), assert.AnyError)
}

// Tilde-form keys carry their modifier as a second parameter ("3;5~" is
// Ctrl-Delete), the same xterm encoding the letter-final forms use after "1;".
// Dropping them loses Ctrl-Delete / Shift-PgUp silently.
func TestMapCSI_TildeFormModifiers(t *testing.T) {
	tests := []struct {
		params string
		key    tcell.Key
		mod    tcell.ModMask
	}{
		{"3;5", tcell.KeyDelete, tcell.ModCtrl},
		{"5;2", tcell.KeyPgUp, tcell.ModShift},
		{"6;3", tcell.KeyPgDn, tcell.ModAlt},
		{"1;6", tcell.KeyHome, tcell.ModShift | tcell.ModCtrl},
		{"2;7", tcell.KeyInsert, tcell.ModAlt | tcell.ModCtrl},
	}
	for _, tc := range tests {
		t.Run(tc.params+"~", func(t *testing.T) {
			ev := mapCSI(tc.params, '~')
			ek, ok := ev.(*tcell.EventKey)
			require.That(t, ok, "expected *EventKey for %q~, got %v", tc.params, ev)
			assert.Equal(t, ek.Key(), tc.key)
			assert.Equal(t, ek.Modifiers(), tc.mod)
		})
	}
}

// Letter-final keys carry their modifier after the "1;" placeholder.
func TestMapCSI_LetterFormModifiers(t *testing.T) {
	tests := []struct {
		params string
		final  byte
		key    tcell.Key
		mod    tcell.ModMask
	}{
		{"1;2", 'A', tcell.KeyUp, tcell.ModShift},
		{"1;3", 'B', tcell.KeyDown, tcell.ModAlt},
		{"1;5", 'C', tcell.KeyRight, tcell.ModCtrl},
		{"1;6", 'D', tcell.KeyLeft, tcell.ModShift | tcell.ModCtrl},
		{"1;7", 'H', tcell.KeyHome, tcell.ModAlt | tcell.ModCtrl},
		{"1;8", 'F', tcell.KeyEnd, tcell.ModShift | tcell.ModAlt | tcell.ModCtrl},
		{"", 'A', tcell.KeyUp, tcell.ModNone},
		{"1;9", 'A', tcell.KeyUp, tcell.ModNone}, // unknown modifier code: key still delivered
	}
	for _, tc := range tests {
		t.Run(tc.params+string(tc.final), func(t *testing.T) {
			ev := mapCSI(tc.params, tc.final)
			ek, ok := ev.(*tcell.EventKey)
			require.That(t, ok, "expected *EventKey for %q%c, got %v", tc.params, tc.final, ev)
			assert.Equal(t, ek.Key(), tc.key)
			assert.Equal(t, ek.Modifiers(), tc.mod)
		})
	}
}
