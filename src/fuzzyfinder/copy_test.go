package fuzzyfinder_test

import (
	"fmt"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	ff "github.com/lczyk/gitgum/src/fuzzyfinder"
)

// clipScreen is a frameScreen with a clipboard.
type clipScreen struct {
	*frameScreen
	copied chan string
}

func newClipScreen(t *testing.T) clipScreen {
	return clipScreen{newFrameScreen(t), make(chan string, 8)}
}

func (s clipScreen) SetClipboard(data []byte) { s.copied <- string(data) }

func TestCopyKey(t *testing.T) {
	t.Parallel()
	scr := newClipScreen(t)
	done := startFind(ff.NewFeedFrom([]string{"\x1b[31mred\x1b[m", "blue"}), ff.Opt{Screen: scr, Ansi: true})
	scr.press(tcell.KeyCtrlY, tcell.KeyUp, tcell.KeyCtrlY)
	assert.Equal(t, <-scr.copied, "red", "the text without its colours")
	assert.Equal(t, <-scr.copied, "blue")
	stillOpen(t, done)
	scr.press(tcell.KeyEsc)
	<-done
}

func TestCopyKey_CopyText(t *testing.T) {
	t.Parallel()
	scr := newClipScreen(t)
	done := startFind(ff.NewFeedFrom(items(2)), ff.Opt{Screen: scr, CopyText: func(id ff.ID) string {
		return fmt.Sprintf("copy of %d", id)
	}})
	scr.press(tcell.KeyUp, tcell.KeyCtrlY)
	assert.Equal(t, <-scr.copied, "copy of 1")
	scr.press(tcell.KeyEsc)
	<-done
}

// With nothing to copy, or nowhere to copy to, the key does nothing.
func TestCopyKey_Nothing(t *testing.T) {
	t.Parallel()
	scr := newClipScreen(t)
	done := startFind(ff.NewFeedFrom(items(2)), ff.Opt{Screen: scr, Query: "zzz"})
	scr.press(tcell.KeyCtrlY)
	stillOpen(t, done)
	scr.press(tcell.KeyEsc)
	<-done
	assert.Equal(t, len(scr.copied), 0)

	plain := newFrameScreen(t)
	done = startFind(ff.NewFeedFrom(items(2)), ff.Opt{Screen: plain})
	plain.press(tcell.KeyCtrlY)
	stillOpen(t, done)
	plain.press(tcell.KeyEsc)
	<-done
}
