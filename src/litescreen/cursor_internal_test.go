package litescreen

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
)

func TestScreen_CursorStyle(t *testing.T) {
	const reset, bar, block = "\x1b[0 q", "\x1b[6 q", "\x1b[2 q"
	s, out, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	s.input = &gatedInput{}
	took := func(what, want string, cs tcell.CursorStyle) {
		t.Helper()
		out.Reset()
		s.SetCursorStyle(cs)
		assert.Equal(t, out.String(), want, what)
	}

	took("before Init it is only remembered", "", tcell.CursorStyleSteadyBar)
	require.NoError(t, s.Init())
	assert.ContainsString(t, out.String(), bar)
	took("no change", "", tcell.CursorStyleSteadyBar)
	took("another", block, tcell.CursorStyleSteadyBlock)
	took("not a style", "", tcell.CursorStyle(7))
	took("not a style", "", tcell.CursorStyle(-1))

	out.Reset()
	require.NoError(t, s.Suspend())
	assert.ContainsString(t, out.String(), reset, "the child gets the terminal's own cursor")
	took("while suspended it is only remembered", "", tcell.CursorStyleSteadyBar)
	require.NoError(t, s.Resume())
	assert.ContainsString(t, out.String(), bar)

	took("back to the terminal's own", reset, tcell.CursorStyleDefault)
	s.SetCursorStyle(tcell.CursorStyleSteadyBar)
	out.Reset()
	s.Fini()
	assert.ContainsString(t, out.String(), reset)
}

// A program that never sets a style leaves the user's cursor alone.
func TestScreen_CursorStyleUntouched(t *testing.T) {
	s, out, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	require.NoError(t, s.Init())
	s.ShowCursor(1, 1)
	s.Show()
	s.Fini()
	assert.That(t, !strings.Contains(out.String(), " q"), "wrote a cursor style: %q", out.String())
}
