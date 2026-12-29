package fuzzyfinder

// clipboardScreen is what a Screen needs on top for the copy key.
// tcell.Screen and litescreen.Screen both have it.
type clipboardScreen interface {
	SetClipboard([]byte)
}

// copyLocked puts the cursor's item on the clipboard.
// Caller must hold f.stateMu.
func (f *finder) copyLocked() {
	f.filterLocked()
	scr, ok := f.term.(clipboardScreen)
	if !ok || len(f.state.matched) == 0 {
		return
	}
	m := f.state.matched[f.state.y]
	text := f.state.items[m]
	if f.opt.CopyText != nil {
		text = f.opt.CopyText(f.state.ids[m])
	}
	if text != "" {
		scr.SetClipboard([]byte(text))
	}
}
