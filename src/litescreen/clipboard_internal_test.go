package litescreen

import (
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
)

func TestScreen_SetClipboard(t *testing.T) {
	s, out, _ := newTestScreen(5, 80, 24, strings.NewReader(""))
	s.input = &gatedInput{}
	sent := func(data string) string {
		out.Reset()
		s.SetClipboard([]byte(data))
		return out.String()
	}
	assert.Equal(t, sent("early"), "", "before Init")
	require.NoError(t, s.Init())
	assert.Equal(t, sent("hi"), "\x1b]52;c;aGk=\x1b\\")
	assert.Equal(t, sent("\x1b[31m\xff\n"), "\x1b]52;c;G1szMW3/Cg==\x1b\\", "any bytes")

	require.NoError(t, s.Suspend())
	assert.Equal(t, sent("hi"), "", "the terminal is the child's")
	require.NoError(t, s.Resume())
	assert.Equal(t, sent("hi"), "\x1b]52;c;aGk=\x1b\\")
	s.Fini()
	assert.Equal(t, sent("hi"), "", "after Fini")
}
