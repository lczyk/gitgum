package litescreen

import "encoding/base64"

// SetClipboard asks the terminal to put data on the system clipboard (OSC 52).
// It works over ssh too, but the terminal may ignore it, and there is no way
// to tell. Inside tmux it needs "set-clipboard on". Does nothing before Init,
// after Fini or while suspended.
func (s *Screen) SetClipboard(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.writeIfLive("\x1b]52;c;" + base64.StdEncoding.EncodeToString(data) + "\x1b\\")
}
