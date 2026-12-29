package litescreen

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
)

// session is a Screen on a modelled terminal that a shell has used before.
type session struct {
	*testing.T
	s    *Screen
	term *vt
	pick func(n int) int
	// shell is what the lines before the region hold, scrolled off or not. It is
	// nil once a resize or a child's output may have changed them.
	shell  []string
	writes int
}

func (se *session) Write(p []byte) (int, error) {
	se.writes++
	se.term.apply(se.T, p)
	return len(p), nil
}

// above returns every line above the region, with the ones scrolled off.
func (se *session) above() []string {
	return slices.Concat(se.term.scrolled, se.term.main()[:se.s.yOrigin])
}

func (se *session) checkShell(when string) {
	if se.shell == nil {
		return
	}
	got := se.above()
	if se.s.fullscreen {
		got = slices.Concat(se.term.scrolled, se.term.main())
	}
	require.That(se.T, len(got) >= len(se.shell), "%s: lines above the region are gone: %q", when, got)
	for i, line := range got {
		want := ""
		if i < len(se.shell) {
			want = se.shell[i]
		}
		require.Equal(se.T, line, want, "%s: line %d above the region", when, i)
	}
}

func (se *session) checkHandedBack(when string) {
	maps.DeleteFunc(se.term.modes, func(_ string, on bool) bool { return !on })
	require.Equal(se.T, fmt.Sprint(se.term.modes), "map[25:true 7:true]", when)
	require.Equal(se.T, se.term.shape, "0", when)
	se.checkShell(when)
}

func (se *session) checkFrame(when string) {
	s, term := se.s, se.term
	for y := range s.fb.height {
		got, want := term.row(s.yOrigin+y), expectedRow(s.fb, y)
		require.That(se.T, slices.Equal(got, want), "%s: row %d: terminal %q vs back %q", when, y, got, want)
	}
	require.Equal(se.T, term.modes["25"], s.cursorShown(), when)
	if s.cursorShown() {
		require.Equal(se.T, [2]int{term.cx, term.cy - s.yOrigin}, [2]int{s.cursorX, s.cursorY}, when)
	}
	se.checkShell(when)
}

func (se *session) step() string {
	s, term, pick := se.s, se.term, se.pick
	switch op := pick(12); op {
	case 0:
		s.Clear()
		return "clear"
	case 1, 2, 3:
		w, h := s.Size()
		for range pick(2 * w) {
			mainc, combc := grapheme.Split(modelAlphabet[pick(len(modelAlphabet))])
			s.SetContent(pick(w+2)-1, pick(h+2)-1, mainc, combc, modelStyles[pick(len(modelStyles))])
		}
		return "draw"
	case 4, 5:
		s.Show()
		return "show"
	case 6:
		if !s.suspended { // something else wrote over the region
			term.cells[s.yOrigin+pick(s.fb.height)][pick(term.w)] = "?"
		}
		s.Sync()
		return "sync"
	case 7:
		s.ShowCursor(pick(term.w+2)-1, pick(term.h+2)-1)
		return "cursor"
	case 8:
		term.resize(1+pick(16), 1+pick(8))
		se.shell = nil
		s.handleResize()
		return "resize"
	case 9:
		if s.suspended {
			require.NoError(se.T, s.Resume())
			return "resume"
		}
		require.NoError(se.T, s.Suspend())
		se.checkHandedBack("suspend")
		if pick(2) == 0 { // a child prints a line
			term.apply(se.T, []byte("child\r\n"[:min(5, term.w-1)]+"\r\n"))
			se.shell = nil
		}
		return "suspend"
	case 10:
		switch pick(4) {
		case 0:
			s.EnableMouse(tcell.MouseFlags(pick(8)))
		case 1:
			s.DisableMouse()
		case 2:
			s.EnablePaste()
		case 3:
			s.DisablePaste()
		}
		return "modes"
	default:
		s.SetCursorStyle(tcell.CursorStyle(pick(9) - 1))
		s.SetClipboard([]byte("copied"))
		return "shape and clipboard"
	}
}

// checkSession runs a whole life of a Screen, with every step taken by pick. It
// checks the lines above the region after each, and the frame after every Show
// and Sync.
func checkSession(t *testing.T, steps int, pick func(n int) int) {
	w, h := 1+pick(16), 1+pick(8)
	se := &session{T: t, term: newVT(w, h, true), pick: pick, shell: []string{}}
	se.term.modes = map[string]bool{"25": true, "7": true}
	se.term.shape = "0"

	// what the shell printed so far, the last line perhaps without a newline
	for i := range pick(h) {
		line := fmt.Sprint(i)
		se.shell = append(se.shell, line)
		se.term.apply(t, []byte(line+"\r\n"))
	}
	if w > 3 && pick(2) == 0 {
		se.shell = append(se.shell, "$")
		se.term.apply(t, []byte("$"))
	}

	s, _, restored := newTestScreen(pick(h+2), w, h, strings.NewReader(""))
	se.s = s
	s.out = se
	s.getSize = func() (int, int) { return se.term.w, se.term.h }
	s.queryCursor = func() (int, int, []byte) { return se.term.cy + 1, se.term.cx + 1, nil }

	require.NoError(t, s.Init())
	se.checkShell("init")
	for i := range steps {
		before, suspended := se.writes, s.suspended
		name := se.step()
		if suspended && s.suspended {
			require.Equal(t, se.writes, before, "%s wrote while suspended", name)
		}
		if !s.suspended {
			if name == "show" || name == "sync" {
				se.checkFrame(fmt.Sprintf("step %d, %s", i, name))
			}
			se.checkShell(fmt.Sprintf("step %d, %s", i, name))
		}
	}
	s.Fini()
	se.checkHandedBack("fini")
	assert.That(t, *restored, "raw mode is undone")
}

func TestSession_MatchesTerminalModel(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 5))
	for range 300 {
		checkSession(t, 60, rng.IntN)
	}
}

func FuzzSession(f *testing.F) {
	f.Add([]byte("0123456789abcdef0123456789abcdef"))
	f.Add([]byte{5, 3, 2, 0, 1, 1, 4, 1, 1, 1, 1, 0, 4, 9, 1, 9, 4, 8, 3, 3, 4})
	f.Fuzz(func(t *testing.T, picks []byte) {
		checkSession(t, 1+len(picks)/4, picker(picks))
	})
}
