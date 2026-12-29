// Package litescreen is a minimal terminal renderer that uses tcell's types
// (Style, Color, Event, Key) without tcell's screen. It opens /dev/tty
// directly so the process's stdin/stdout remain free for piping, and
// implements the subset of the tcell.Screen surface a cell-grid TUI needs:
// Init/Fini/Size/SetContent/Clear/Show/Sync/ShowCursor/HideCursor/
// SetCursorStyle/SetClipboard/EnablePaste/DisablePaste/EnableMouse/
// DisableMouse/ChannelEvents. No terminfo: the output is the xterm dialect (CSI
// cursor moves, SGR, DECSCUSR, OSC 52, DEC private modes 1049/25/7/2026/2004
// and 1000/1002/1003/1006 for the mouse), which every terminal in current use
// speaks; what a terminal doesn't know it ignores. Input covers UTF-8 runes,
// the control bytes, Alt as an ESC prefix, the CSI/SS3 editing, arrow and
// function keys with xterm modifiers, bracketed paste and the mouse.
// Suspend/Resume hand the terminal to a child process and take it back.
//
// The renderer was developed based on fzf's LightRenderer (junegunn/fzf,
// src/tui/light.go). The architecture, ANSI handling approach, and several
// specific techniques -- opening /dev/tty for I/O, using DSR (\e[6n) to
// discover cursor position, scrolling via makeSpace, the ESC-disambiguation
// timeout -- all come from there. Code is freshly written, not copied, but
// credit is due. fzf is MIT-licensed; see LICENSE-fzf at the repo root.
package litescreen

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/gitgum/src/litescreen/ansi"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
	"github.com/mattn/go-runewidth"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// hooks bundles every OS-side dependency the renderer touches. Production
// wires these to /dev/tty + term + os/signal in realHooks(); tests pass
// stubs so Init/handleResize/Fini run without real terminals or global
// signal handlers. Embedded into Screen so call sites read as s.enterRaw().
type hooks struct {
	enterRaw func() (restore func(), err error)
	getSize  func() (int, int)
	// queryCursor returns the 1-indexed cursor position at Init time (0 =
	// unknown, so fall back to bottom-anchored layout) plus any type-ahead the
	// user typed before the screen was ready -- Init replays it into the key
	// stream instead of dropping it.
	queryCursor func() (row, col int, pending []byte)
	// discardInput drops input that is waiting or just about to arrive.
	discardInput func()
	closeIO      func()
	notifyWinch  func(chan<- os.Signal)
	notifySig    func(chan<- os.Signal)
	stopSignal   func(chan<- os.Signal)
	// raiseSignal sends sig to the process after the screen has withdrawn
	// its own registration, so whoever else listens for it decides what
	// happens; with nobody listening the default action ends the process.
	raiseSignal func(os.Signal)
}

// realHooks wires hooks to real /dev/tty + term + os/signal calls. The fd
// is captured once; in/out are closed by closeIO.
func realHooks(in *os.File, out *os.File) hooks {
	fd := int(in.Fd())
	return hooks{
		enterRaw: func() (func(), error) {
			st, err := term.MakeRaw(fd)
			if err != nil {
				return nil, err
			}
			return func() { term.Restore(fd, st) }, nil
		},
		getSize: func() (int, int) {
			w, h, err := term.GetSize(fd)
			if err != nil || w <= 0 || h <= 0 {
				return 80, 24
			}
			return w, h
		},
		queryCursor:  func() (int, int, []byte) { return queryCursorPos(in, out) },
		discardInput: func() { discardInput(fd) },
		closeIO:      func() { in.Close(); out.Close() },
		notifyWinch:  func(ch chan<- os.Signal) { signal.Notify(ch, syscall.SIGWINCH) },
		notifySig: func(ch chan<- os.Signal) {
			// SIGHUP is left alone, as there is no terminal left to restore.
			// Catching an ignored signal would undo the ignore.
			for _, sig := range []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT} {
				if !signal.Ignored(sig) {
					signal.Notify(ch, sig)
				}
			}
		},
		stopSignal:  signal.Stop,
		raiseSignal: func(sig os.Signal) { syscall.Kill(syscall.Getpid(), sig.(syscall.Signal)) },
	}
}

// inputSource abstracts readLoop's view of input. Production wraps /dev/tty
// with SetNonblock + EAGAIN-poll semantics; tests can swap in any reader
// (with or without simulated EAGAIN) without needing a real *os.File.
//
// Lifecycle: setup once before reads, teardown once after. read returns
// errNoData when no bytes are available right now (caller waits and
// retries) or any other error to signal end-of-stream.
type inputSource interface {
	setup() error
	teardown()
	read(buf []byte) (int, error)
}

// waiter is the optional half of an inputSource that can block until input
// is ready instead of being polled. readLoop uses it when present; Fini
// calls wake so a blocked wait returns at once instead of at its timeout.
// Sources without it are polled every pollInterval.
type waiter interface {
	wait(timeout time.Duration)
	wake()
}

const (
	// pollInterval paces readLoop on sources that cannot wait: snappy
	// enough that keystrokes feel responsive, slack enough not to spin.
	pollInterval = 2 * time.Millisecond
	// waitTimeout bounds a wait so a lost wake can only ever delay Fini,
	// never hang it.
	waitTimeout = 250 * time.Millisecond
)

// errNoData is the sentinel inputSource.read returns when no bytes are
// ready right now. Distinct from real errors so readLoop can poll instead
// of exiting.
var errNoData = errors.New("nonblocking read: no data ready")

// waitReadable blocks until one of fds has input or timeout passes, and
// reports which are ready. A signal ends the wait early with none ready.
//
// darwin needs select(2): its poll(2) doesn't support devices and returns at
// once for /dev/tty, so a loop around it would spin.
func waitReadable(timeout time.Duration, fds ...int) []bool {
	if runtime.GOOS == "darwin" {
		return selectReadable(timeout, fds)
	}
	return pollReadable(timeout, fds)
}

func pollReadable(timeout time.Duration, fds []int) []bool {
	set := make([]unix.PollFd, len(fds))
	for i, fd := range fds {
		set[i] = unix.PollFd{Fd: int32(fd), Events: unix.POLLIN}
	}
	ready := make([]bool, len(fds))
	// Rounded up, so a wait never ends just short of a deadline.
	ms := (max(timeout, 0) + time.Millisecond - 1) / time.Millisecond
	if n, err := unix.Poll(set, int(ms)); err != nil || n == 0 {
		return ready
	}
	for i := range set {
		ready[i] = set[i].Revents != 0
	}
	return ready
}

func selectReadable(timeout time.Duration, fds []int) []bool {
	ready := make([]bool, len(fds))
	var set unix.FdSet
	highest := 0
	for _, fd := range fds {
		if fd >= unix.FD_SETSIZE {
			// Doesn't fit in the set: pace the caller's reads instead.
			time.Sleep(min(max(timeout, 0), pollInterval))
			return ready
		}
		set.Set(fd)
		highest = max(highest, fd)
	}
	tv := unix.NsecToTimeval(max(timeout, 0).Nanoseconds())
	if n, err := unix.Select(highest+1, &set, nil, nil, &tv); err != nil || n == 0 {
		return ready
	}
	for i, fd := range fds {
		ready[i] = set.IsSet(fd)
	}
	return ready
}

// fdInput wraps an *os.File with raw nonblocking syscall.Read and a blocking
// wait. Production uses this for /dev/tty so close(fd) interrupts the
// reader cleanly (close alone doesn't unblock a stranded blocking read on
// darwin).
//
// The fd is captured once in setup and reused in read. *os.File.Fd() must
// NOT be called on every read: each call invokes pfd.SetBlocking(), which
// clears O_NONBLOCK and turns syscall.Read back into a blocking call,
// stranding readLoop until kernel data arrives.
//
// wait watches the fd together with the read end of a private pipe; wake
// writes a byte to the other end, which is how Fini gets a blocked wait to
// return from another goroutine. The pipe lives from setup to teardown; mu
// keeps wake from touching descriptors that are not (or no longer) ours.
type fdInput struct {
	f  *os.File
	fd int

	mu           sync.Mutex
	wakeR, wakeW int // -1 outside setup..teardown
}

func newFdInput(f *os.File) *fdInput {
	return &fdInput{f: f, wakeR: -1, wakeW: -1}
}

func (i *fdInput) setup() error {
	i.fd = int(i.f.Fd())
	if err := syscall.SetNonblock(i.fd, true); err != nil {
		return err
	}
	var p [2]int
	// The lock keeps a fork from landing before the flags are set; darwin has
	// no pipe2 to do both at once.
	syscall.ForkLock.RLock()
	err := unix.Pipe(p[:])
	if err == nil {
		unix.CloseOnExec(p[0])
		unix.CloseOnExec(p[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return err
	}
	i.mu.Lock()
	i.wakeR, i.wakeW = p[0], p[1]
	i.mu.Unlock()
	return nil
}

func (i *fdInput) teardown() {
	syscall.SetNonblock(i.fd, false)
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.wakeR >= 0 {
		unix.Close(i.wakeR)
		unix.Close(i.wakeW)
		i.wakeR, i.wakeW = -1, -1
	}
}

func (i *fdInput) read(buf []byte) (int, error) {
	n, err := syscall.Read(i.fd, buf)
	if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
		return 0, errNoData
	}
	return n, err
}

// wait blocks until the fd is readable, wake is called, or timeout passes.
// A wake byte is drained so the next wait blocks again. EINTR (a SIGWINCH
// landing mid-wait) just returns early; the caller loops.
func (i *fdInput) wait(timeout time.Duration) {
	i.mu.Lock()
	wakeR := i.wakeR
	i.mu.Unlock()
	if wakeR < 0 {
		waitReadable(timeout, i.fd)
		return
	}
	if ready := waitReadable(timeout, i.fd, wakeR); ready[1] {
		var drain [16]byte
		unix.Read(wakeR, drain[:])
	}
}

// wake makes a concurrent wait return. Safe to call at any time; outside
// setup..teardown it does nothing.
func (i *fdInput) wake() {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.wakeW >= 0 {
		unix.Write(i.wakeW, []byte{0})
	}
}

// readerInput wraps any io.Reader. Setup/teardown are no-ops; read
// delegates directly. Suitable for tests with bounded readers (e.g.
// strings.Reader); production must use fdInput because a blocking
// io.Reader.Read on /dev/tty would strand readLoop on darwin.
type readerInput struct{ r io.Reader }

func (i *readerInput) setup() error                 { return nil }
func (i *readerInput) teardown()                    {}
func (i *readerInput) read(buf []byte) (int, error) { return i.r.Read(buf) }

// inputFor picks the right inputSource for a given io.Reader: fdInput for
// real *os.File, readerInput otherwise.
func inputFor(r io.Reader) inputSource {
	if f, ok := r.(*os.File); ok {
		return newFdInput(f)
	}
	return &readerInput{r: r}
}

// Screen is an ANSI terminal renderer that uses tcell's types without tcell's
// screen. Show diffs a back buffer against the last-drawn front buffer and
// emits only the changed cells as ANSI sequences. Input is parsed off /dev/tty
// in a goroutine, with a short timeout to disambiguate bare ESC from the start
// of an escape sequence.
//
// Two modes are selected by the height passed to New, resolved at Init and
// again at Resume (a resize never flips it):
//   - fullscreen (height == 0 or resolved rows >= termH): alt-screen via
//     \e[?1049h, restored on Fini
//   - inline (height nonzero, resolved rows < termH): occupies N rows on the
//     main screen, preserving prior terminal output above
type Screen struct {
	hooks // OS hooks; embedded so callers say s.enterRaw, s.getSize, etc.

	in    io.Reader   // input bytes (real /dev/tty in production, anything in tests)
	input inputSource // readLoop's view of in; lazily derived from in if nil at Init time
	out   io.Writer   // output bytes

	height  int // raw height arg to New; see resolveHeight
	yOrigin int // first row of region (0-indexed); 0 in fullscreen

	// fullscreen records the render mode resolved at Init (and again at
	// Resume): resize never flips it, and Fini keys its cleanup off it.
	// yOrigin alone can't encode the mode -- an inline region anchored at the
	// terminal's top row also has yOrigin == 0.
	fullscreen bool

	restore func() // set by Init via enterRaw, called by cleanup

	// phase orders the lifecycle: Init is accepted once, from phaseNew, and
	// Fini keys what it has to undo off how far Init got. Guarded by mu.
	phase lifecycle

	mu               sync.Mutex
	fb               *framebuf
	cursorX, cursorY int
	cursorVisible    bool

	// paste records whether bracketed paste mode is wanted. Applied by Init,
	// toggled by EnablePaste/DisablePaste, undone by cleanup. Guarded by mu.
	paste bool

	// mouse holds the mouse events wanted, 0 for none, kept across Suspend
	// like paste. mouseDown is set while a button is down, and mouseHeld when it
	// was pressed inside the region. mouseUsed is set once the terminal has been
	// asked for the mouse since takeOver. Guarded by mu.
	mouse     tcell.MouseFlags
	mouseDown bool
	mouseHeld bool
	mouseUsed bool

	// cursorStyle is the cursor shape wanted, kept across Suspend like paste.
	// Guarded by mu.
	cursorStyle tcell.CursorStyle

	winch chan os.Signal

	// finished is closed by Fini, so a ChannelEvents blocked handing over an
	// event nobody is receiving still ends.
	finished chan struct{}

	// signal-driven cleanup. SIGINT/SIGTERM mid-run leaves terminal in
	// raw mode + alt-screen + cursor hidden if we don't intercept. cleanup
	// runs at most once, from either Fini or the signal goroutine.
	sigCh       chan os.Signal
	cleanupOnce sync.Once
	finiOnce    sync.Once

	// done records that cleanup has run and the terminal has been handed back
	// to the shell. Guarded by mu, which cleanup and every terminal write
	// already take, so a write either completes before the handover or is
	// dropped -- it can never interleave. Without it a draw still in flight
	// when Fini lands (Ctrl-C mid-render, or a background redraw a consumer
	// hasn't joined) writes cursor moves and SGR onto the restored terminal,
	// corrupting whatever the shell prints next.
	done bool

	// suspended records that Suspend handed the terminal back and Resume has
	// not taken it again: no writes, no input, nothing for cleanup to undo.
	// Guarded by mu.
	suspended bool

	// readLoop lifecycle: startReader spawns it (Init, Resume) and stopReader
	// closes readStop and waits on readDone (Fini, Suspend). Starting from the
	// caller's goroutine rather than ChannelEvents guarantees start happens-before
	// the stop wait for the race detector. bytesCh outlives suspends; readLoop
	// closes it on EOF (inputEOF), Fini otherwise.
	readStop chan struct{}
	readDone chan struct{}
	bytesCh  chan byte
	inputEOF bool

	// partialCol is the cursor column to return to on the line above an inline
	// region, when that line was left without a newline; 0 for none. A resize
	// can move or rewrap the line, so it forgets the column.
	partialCol int

	// pending is type-ahead captured by queryCursor at Init (keystrokes typed
	// before the screen was ready). readLoop replays it ahead of live input.
	// Set once in Init before the readLoop goroutine starts and only touched by
	// that goroutine after, so no lock is needed.
	pending []byte
}

type lifecycle int

const (
	phaseNew      lifecycle = iota // constructed; tty fds open, nothing else
	phaseRunning                   // Init succeeded
	phaseFinished                  // Fini ran, or Init failed and released the fds
)

// resolveHeight turns the user-supplied Height value into an actual row
// count given the current terminal height. Returns (rows, fullscreen).
//
//	h == 0           fullscreen
//	h > 0            exactly h rows
//	h < 0            termH + h (e.g. -2 -> leave 2 rows visible above)
//
// Clamps to [1, termH]; if the request meets or exceeds termH, returns
// fullscreen.
func resolveHeight(h, termH int) (int, bool) {
	if h == 0 {
		return termH, true
	}
	rows := h
	if rows < 0 {
		rows = termH + rows
	}
	if rows < 1 {
		rows = 1
	}
	if rows >= termH {
		return termH, true
	}
	return rows, false
}

type liteCell struct {
	mainc rune
	combc []rune
	style tcell.Style
}

// framebuf is the rendering compositor: holds the back (intended) and front
// (last-drawn) cell grids and produces ANSI byte streams that transform
// front into back. Pulled out of Screen so the diff/SGR/wide-rune logic
// is testable without /dev/tty.
type framebuf struct {
	width, height int
	back, front   [][]liteCell

	// Cursor state last emitted to the terminal -- the cursor's analogue of
	// front. Without it flush can't distinguish "nothing changed at all" from
	// "no cell changed but the cursor moved", so it would have to emit the
	// hide/reposition/show framing on every call; at redraw rates that framing
	// alone is a visible cursor blink. cursorSynced is false until the first
	// flush and reset by resize/invalidate, so a frame that can't trust the
	// terminal's cursor re-asserts it.
	frontCX, frontCY   int
	frontCursorVisible bool
	cursorSynced       bool
}

func newFramebuf(w, h int) *framebuf {
	f := &framebuf{}
	f.resize(w, h)
	return f
}

// resize (re)allocates the buffers to the given dimensions. front is filled
// with a sentinel (mainc=-1) so the next flush emits every cell;
// back is filled with blanks.
func (f *framebuf) resize(w, h int) {
	f.width, f.height = w, h
	f.front = make([][]liteCell, h)
	f.back = make([][]liteCell, h)
	for y := range h {
		f.front[y] = make([]liteCell, w)
		f.back[y] = make([]liteCell, w)
		for x := range w {
			f.front[y][x] = liteCell{mainc: -1}
			f.back[y][x] = liteCell{mainc: ' '}
		}
	}
	f.cursorSynced = false
}

// invalidate marks every front cell -- and the cursor -- as unknown, so the
// next flush re-emits the whole grid instead of a diff. Used by Sync to paint
// over writes from another process that the diff can't know about.
func (f *framebuf) invalidate() {
	for y := 0; y < f.height; y++ {
		for x := 0; x < f.width; x++ {
			f.front[y][x] = liteCell{mainc: -1}
		}
	}
	f.cursorSynced = false
}

// clear blanks the back buffer.
func (f *framebuf) clear() {
	for y := 0; y < f.height; y++ {
		for x := 0; x < f.width; x++ {
			f.back[y][x] = liteCell{mainc: ' '}
		}
	}
}

// set writes a cell into the back buffer, ignoring out-of-range coordinates.
// The combining runes are copied: the caller may reuse its slice, and after a
// flush the same cell is shared with front.
func (f *framebuf) set(x, y int, c liteCell) {
	if x < 0 || x >= f.width || y < 0 || y >= f.height {
		return
	}
	if len(c.combc) > 0 {
		c.combc = slices.Clone(c.combc)
	}
	f.back[y][x] = c
}

// bufPool reuses output buffers across Show/Sync calls. The hot path emits
// a few KB on diff redraws and ~width*height*10 on full repaints; without
// pooling each call paid 1-2 allocs (the backing array, plus the prelude
// scratch when it escaped through io.Writer.Write).
var bufPool = sync.Pool{
	New: func() any { return new(bytes.Buffer) },
}

// flush returns the ANSI byte stream that updates the terminal from front to
// back at yOrigin (0-indexed terminal row of framebuf row 0), and updates
// front to match back.
func (f *framebuf) flush(yOrigin, cx, cy int, cursorVisible bool) []byte {
	var buf bytes.Buffer
	f.flushTo(&buf, yOrigin, cx, cy, cursorVisible)
	return buf.Bytes()
}

// Per-frame framing.
//
// ?2026h/l is DEC synchronized output (BSU/ESU): the terminal buffers
// everything between them and presents it in one go. Without it a frame is
// displayed as it arrives, so the cursor is visibly absent for as long as the
// payload takes to land -- on a full repaint that is tens of KB, and at redraw
// rates it reads as a blinking cursor. Terminals that don't implement mode
// 2026 ignore the sequence, same as any other unknown private mode.
//
// ?25l hides the cursor for terminals without 2026; ?7l disables auto-wrap
// (DECAWM) while drawing. Without ?7l, emitting a cell in the bottom-right
// corner advances the cursor to a new line -- at the bottom of the terminal
// that triggers a scroll, which moves our region under us and corrupts
// subsequent renders. Both are restored before endFrame.
const (
	beginFrame = "\x1b[?2026h\x1b[?25l\x1b[?7l"
	endFrame   = "\x1b[?2026l"
)

// width returns the columns the cell takes; 0 for one that has nothing to
// show, like the sentinel (mainc -1).
func (c liteCell) width() int { return grapheme.CellWidth(c.mainc, c.combc) }

// spread returns the most columns the cell takes on a terminal that draws the
// runes of a cluster one by one.
func (c liteCell) spread() int {
	n := runewidth.RuneWidth(c.mainc)
	for _, r := range c.combc {
		if r == '\ufe0f' {
			n++ // asks for the emoji form of the rune before, which can be wider
		}
		n += runewidth.RuneWidth(r)
	}
	return n
}

func isWide(c liteCell) bool { return c.width() > 1 }

// phantomIntact reports whether the second half of a wide back cell at x is
// still what the terminal shows. A narrow write one column to the left blanks
// the whole rune and leaves the phantom slot forgotten, so the main cell must
// be re-emitted even though back and front agree on it. Narrow cells, and a
// wide cell in the last column (which is drawn blank), have no phantom.
func (f *framebuf) phantomIntact(x, y int, c liteCell) bool {
	if !isWide(c) || x+1 >= f.width {
		return true
	}
	return cellEqual(c, f.front[y][x+1])
}

// forgetWideAt marks the far half of a wide rune drawn at front (x, y) as
// unknown. front stores the same cell in both halves, so a phantom slot looks
// like a left half; forgetting one column past a phantom costs a spurious
// re-emit of that cell and nothing else.
func (f *framebuf) forgetWideAt(x, y int) {
	if isWide(f.front[y][x]) && x+1 < f.width {
		f.front[y][x+1] = liteCell{mainc: -1}
	}
}

// cursorInSync reports whether the terminal's cursor already is where this
// frame wants it. Position is only compared when the cursor is visible: while
// hidden it can sit anywhere, since the next visible frame repositions it.
func (f *framebuf) cursorInSync(cx, cy int, visible bool) bool {
	if !f.cursorSynced || f.frontCursorVisible != visible {
		return false
	}
	return !visible || (f.frontCX == cx && f.frontCY == cy)
}

// flushTo writes the front-to-back transform into buf. Production callers
// (Show, Sync) pass a pooled buffer; tests call the simpler flush wrapper
// when they want a fresh []byte. Writes nothing at all when the frame is a
// no-op, so an idle screen is silent on the wire.
//
// Callers must invalidate the front buffer whenever yOrigin moves: both the
// cell diff and the cursor-sync check assume the region has not shifted
// underneath it. Screen.handleResize does both in one step.
func (f *framebuf) flushTo(buf *bytes.Buffer, yOrigin, cx, cy int, cursorVisible bool) {
	frameAt := buf.Len()
	buf.WriteString(beginFrame)
	bodyAt := buf.Len()

	var prevStyle tcell.Style
	var styleSet bool
	// stack scratch for strconv.AppendInt: reused across every CUP emit
	// to avoid the per-call allocs fmt.Fprintf makes once coordinates exceed
	// Go's small-int interface cache (~255)
	var scratch [20]byte
	// Cursor positioning is 1-indexed and absolute. Add yOrigin to shift fb
	// row 0 to the region's first terminal row.
	moveTo := func(x, y int) {
		buf.WriteString("\x1b[")
		buf.Write(strconv.AppendInt(scratch[:0], int64(yOrigin+y+1), 10))
		buf.WriteByte(';')
		buf.Write(strconv.AppendInt(scratch[:0], int64(x+1), 10))
		buf.WriteByte('H')
	}

	for y := 0; y < f.height; y++ {
		for x := 0; x < f.width; x++ {
			c := f.back[y][x]
			if cellEqual(c, f.front[y][x]) && f.phantomIntact(x, y, c) {
				// Wide cells leave a phantom slot; if main cell unchanged,
				// the phantom doesn't need re-emission either.
				if isWide(c) {
					x++
				}
				continue
			}

			// Writing a cell destroys any wide rune it overlaps: terminals
			// blank both halves when either is overwritten. Forget the other
			// half in front so the diff re-emits it rather than trusting a
			// glyph that is no longer on screen.
			w := c.width()
			f.forgetWideAt(x, y)
			if w > 1 && x+1 < f.width {
				f.forgetWideAt(x+1, y)
			}

			moveTo(x, y)

			if !styleSet || c.style != prevStyle {
				buf.WriteString("\x1b[m")
				buf.WriteString(ansi.StyleToSGR(c.style))
				prevStyle = c.style
				styleSet = true
			}

			f.front[y][x] = c

			// Control runes and zero-width runes (combining marks, zero-width
			// space, joiners) are drawn blank. Emitted raw the former desync
			// the terminal (a stray ESC starts an escape sequence, TAB/CR move
			// the cursor) and the latter merge into the glyph to the left
			// without filling their own column; either way the cell-grid model
			// breaks. Content strings can carry them -- filenames from find, a
			// trailing bare ESC in ansi input.
			//
			// A 2-column character in the last column has no room for its
			// second half; terminals disagree on clip vs wrap vs shift, so it
			// is drawn blank too (fzf does the same).
			if w == 0 || w > 1 && x == f.width-1 {
				buf.WriteByte(' ')
				continue
			}

			// Terminals disagree on the width of a cluster. One that draws a
			// 2-column cluster in one column leaves old content in the second,
			// so blank both first.
			if len(c.combc) > 0 && w > 1 {
				buf.WriteString("  ")
				moveTo(x, y)
			}
			buf.WriteRune(c.mainc)
			for _, r := range c.combc {
				if !unicode.IsControl(r) {
					buf.WriteRune(r)
				}
			}
			// A terminal that draws the runes of a cluster one by one paints
			// over the cells to its right. Forget those, so they are drawn
			// again on top.
			if len(c.combc) > 0 {
				for i := x + w; i < min(x+c.spread(), f.width); i++ {
					f.forgetWideAt(i, y)
					f.front[y][i] = liteCell{mainc: -1}
				}
			}

			if w > 1 {
				// Wide cell: mark phantom slot consumed.
				f.front[y][x+1] = c
				x++
			}
		}
	}

	if buf.Len() == bodyAt && f.cursorInSync(cx, cy, cursorVisible) {
		// Nothing to say: no cell changed and the cursor already sits where
		// this frame wants it. Emitting the framing regardless would toggle
		// the cursor off and back on for no reason, which at redraw rates is
		// exactly the blink we are trying to avoid.
		buf.Truncate(frameAt)
		return
	}

	buf.WriteString("\x1b[m\x1b[?7h") // restore auto-wrap
	if cursorVisible {
		moveTo(cx, cy)
		buf.WriteString("\x1b[?25h")
	}
	buf.WriteString(endFrame)

	f.frontCX, f.frontCY = cx, cy
	f.frontCursorVisible = cursorVisible
	f.cursorSynced = true
}

// Options configure construction of a Screen with custom IO and/or size
// reporting. Use with NewWithOptions when you need to redirect output (e.g.
// to a bytes.Buffer for tests, or a remote pty for embedding the screen in
// a larger UI). When In or Out is set, the Screen runs in "headless" mode:
// no raw mode is entered, no signal handlers are registered, and Size
// queries fall back to the user-supplied Size func (default 80x24). The
// caller is then responsible for whatever terminal management is needed.
type Options struct {
	// Height policy. See New for semantics.
	Height int
	// In is the input source. Default: opens /dev/tty.
	In io.Reader
	// Out is the output destination. Default: opens /dev/tty.
	Out io.Writer
	// Size reports terminal dimensions. Default: real ioctl on /dev/tty
	// when In/Out are unset; 80x24 when In or Out is overridden.
	Size func() (w, h int)
}

// New constructs a Screen with the given height policy:
//
//	0   fullscreen (alt-screen, preserves nothing above)
//	N>0 exactly N rows at the bottom; prior output preserved above
//	N<0 terminal_rows + N (e.g. -2 leaves 2 rows visible above)
//
// IO goes to /dev/tty. For custom IO, see NewWithOptions.
func New(height int) (*Screen, error) {
	return NewWithOptions(Options{Height: height})
}

// NewWithOptions constructs a Screen with custom IO and/or size reporting.
// If In and Out are both unset, behaviour matches New (opens /dev/tty with
// raw mode and signal handlers). If either is set, the Screen runs headless.
func NewWithOptions(opts Options) (*Screen, error) {
	headless := opts.In != nil || opts.Out != nil
	if !headless {
		in, err := os.OpenFile("/dev/tty", os.O_RDONLY, 0)
		if err != nil {
			return nil, fmt.Errorf("open /dev/tty for read: %w", err)
		}
		out, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
		if err != nil {
			in.Close()
			return nil, fmt.Errorf("open /dev/tty for write: %w", err)
		}
		return &Screen{
			hooks:  realHooks(in, out),
			in:     in,
			out:    out,
			height: opts.Height,
		}, nil
	}

	in := opts.In
	if in == nil {
		in = strings.NewReader("")
	}
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	size := opts.Size
	if size == nil {
		size = func() (int, int) { return 80, 24 }
	}
	return &Screen{
		hooks:  headlessHooks(size),
		in:     in,
		out:    out,
		height: opts.Height,
	}, nil
}

// headlessHooks returns hooks with no /dev/tty / signal side effects.
func headlessHooks(size func() (int, int)) hooks {
	return hooks{
		enterRaw:     func() (func(), error) { return func() {}, nil },
		getSize:      size,
		queryCursor:  func() (int, int, []byte) { return 0, 0, nil },
		discardInput: func() {},
		closeIO:      func() {},
		notifyWinch:  func(chan<- os.Signal) {},
		notifySig:    func(chan<- os.Signal) {},
		stopSignal:   func(chan<- os.Signal) {},
		raiseSignal:  func(os.Signal) {},
	}
}

// queryCursorPos asks the terminal for the cursor's current position using DSR
// (\e[6n) and parses the cursor-position report (\e[<row>;<col>R). Returns the
// 1-indexed (row, col) -- (0, 0) on error/timeout so callers fall back to
// bottom-anchored layout -- and any type-ahead typed before the screen was
// ready, so Init can replay it into the key stream instead of dropping it.
//
// Type-ahead sits in the tty queue ahead of (or interleaved with) the reply, so
// we read everything queued, extract the position via splitCPR, and return the
// non-CPR bytes. Stray CPRs (e.g. a stale reply from a prior query) are dropped
// rather than replayed as keys.
//
// Uses raw non-blocking syscall.Read + waitReadable: *os.File's runtime poller
// doesn't reliably support SetReadDeadline on /dev/tty on darwin, and a
// goroutine with a blocking Read could strand a reader that steals later keys.
func queryCursorPos(in *os.File, out *os.File) (row, col int, pending []byte) {
	fd := int(in.Fd())
	if err := syscall.SetNonblock(fd, true); err != nil {
		return 0, 0, nil
	}
	defer syscall.SetNonblock(fd, false)

	var got []byte
	buf := make([]byte, 64)

	// Drain whatever's already queued -- type-ahead typed while the caller was
	// still preparing -- before the query, keeping it (unlike a plain flush) so
	// it can be replayed once the reply is separated out below.
	for range 16 {
		n, err := syscall.Read(fd, buf)
		if n > 0 {
			got = append(got, buf[:n]...)
			continue
		}
		if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK || n == 0 {
			break
		}
	}

	if _, err := out.Write([]byte("\x1b[6n")); err != nil {
		_, _, pending = splitCPR(got)
		return 0, 0, pending
	}

	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		n, err := syscall.Read(fd, buf)
		if n > 0 {
			got = append(got, buf[:n]...)
			// Stop once a *complete* CPR is in hand -- a bare typed 'R' or a
			// half-arrived reply mustn't cut the read short.
			if row, _, _ = splitCPR(got); row > 0 {
				break
			}
			continue
		}
		if err == syscall.EAGAIN || err == syscall.EWOULDBLOCK {
			// Block until the reply lands or the deadline passes; EINTR
			// just comes back around to the deadline check.
			waitReadable(time.Until(deadline), fd)
			continue
		}
		// EOF (0, nil) or a real error: no reply is coming.
		break
	}

	row, col, pending = splitCPR(got)
	return row, col, pending
}

// splitCPR scans b for cursor-position reports (\e[<row>;<col>R) the terminal
// writes in reply to a DSR query. It returns the position in the last such
// report (0, 0 if none) and b with every report removed -- what's left is
// genuine type-ahead. The last report wins because our fresh reply trails any
// stale one.
func splitCPR(b []byte) (row, col int, rest []byte) {
	for i := 0; i < len(b); {
		if r, c, n, ok := matchCPR(b[i:]); ok {
			row, col = r, c
			i += n
			continue
		}
		rest = append(rest, b[i])
		i++
	}
	return row, col, rest
}

// cprMaxDigits bounds a coordinate in a cursor-position report. No terminal
// has five-digit dimensions; a longer run of digits is not a report, and
// parsing it would overflow int.
const cprMaxDigits = 5

// matchCPR reports whether b starts with a cursor-position report
// (\e[<row>;<col>R) and, if so, the position and the byte length consumed. It
// deliberately rejects anything else (bare ESC, arrow keys \e[A, an unfinished
// \e[24;1) so splitCPR preserves those bytes as type-ahead.
func matchCPR(b []byte) (row, col, n int, ok bool) {
	if len(b) < 2 || b[0] != 0x1b || b[1] != '[' {
		return 0, 0, 0, false
	}
	i := 2
	rowStart := i
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
	}
	if i == rowStart || i-rowStart > cprMaxDigits || i >= len(b) || b[i] != ';' {
		return 0, 0, 0, false
	}
	for _, c := range b[rowStart:i] {
		row = row*10 + int(c-'0')
	}
	i++ // skip ';'
	colStart := i
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
	}
	if i == colStart || i-colStart > cprMaxDigits || i >= len(b) || b[i] != 'R' {
		return 0, 0, 0, false
	}
	for _, c := range b[colStart:i] {
		col = col*10 + int(c-'0')
	}
	return row, col, i + 1, true // +1 for 'R'
}

// Init enters raw mode, lays out the region, and starts the input and signal
// goroutines. It is accepted once; a second call, or one after Fini, returns
// an error. On failure the tty handles are released and the Screen is spent.
//
// The whole call runs under mu with the signal handler registered first:
// a signal that lands anywhere in Init -- the cursor query alone can take
// 200ms -- is handled once Init has finished, when there is a grid to hand
// back. Registered last, the default action would end the process in raw
// mode half way through the layout.
func (s *Screen) Init() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch s.phase {
	case phaseRunning:
		return errors.New("litescreen: Init called twice")
	case phaseFinished:
		return errors.New("litescreen: Init after Fini")
	}
	s.phase = phaseRunning

	s.sigCh = make(chan os.Signal, 1)
	s.notifySig(s.sigCh)
	go s.signalLoop(s.sigCh)

	restore, err := s.enterRaw()
	if err != nil {
		// Callers bail on an Init error without calling Fini, so the
		// registration and the tty fds opened at construction must be
		// released here.
		s.stopSignal(s.sigCh)
		close(s.sigCh)
		s.closeIO()
		s.phase = phaseFinished
		return fmt.Errorf("raw mode: %w", err)
	}
	s.restore = restore

	w, termH := s.getSize()
	cursorRow, cursorCol, pending := s.queryCursor()
	s.pending = pending
	s.takeOver(w, termH, cursorRow, cursorCol)

	if s.input == nil {
		s.input = inputFor(s.in)
	}
	s.bytesCh = make(chan byte, 256)
	s.startReader()

	s.finished = make(chan struct{})
	s.winch = make(chan os.Signal, 1)
	s.notifyWinch(s.winch)
	return nil
}

// initSequence is the pure-byte composition for Init: given the user's
// height policy, current terminal size, and current cursor position
// (1-indexed, 0 = unknown), returns the byte stream to emit, the resolved
// yOrigin, a fresh framebuf, and the resolved render mode. Pulled out of Init
// so the byte stream is testable without /dev/tty + raw mode + signals.
func initSequence(height, termW, termH, cursorRow, cursorCol int) (out []byte, yOrigin int, fb *framebuf, fullscreen bool) {
	rows, fullscreen := resolveHeight(height, termH)
	fb = newFramebuf(termW, rows)
	var buf bytes.Buffer
	if fullscreen {
		// Enter alt-screen, clear, home cursor, hide cursor.
		buf.WriteString("\x1b[?1049h\x1b[2J\x1b[H\x1b[?25l")
		yOrigin = 0
	} else {
		// Inline: emit (rows-1) newlines from current cursor position to
		// scroll content up if needed, leaving `rows` rows free for the
		// region. Region anchors at the cursor's current row, or the next one
		// if that row holds text, when there's space below; otherwise it
		// sticks to the bottom of the terminal.
		buf.WriteString("\x1b[?25l")
		anchor := cursorRow
		if anchor <= 0 || anchor > termH {
			anchor = termH
		}
		if cursorCol > 1 {
			// The line holds output that didn't end in a newline. Keep it and
			// start on the next one.
			buf.WriteString("\r\n")
			anchor = min(anchor+1, termH)
		}
		for range rows - 1 {
			buf.WriteByte('\n')
		}
		// finalRow = where cursor lands after the newlines (1-indexed).
		// yOrigin = first row of region (0-indexed) = finalRow - rows.
		finalRow := min(anchor+rows-1, termH)
		yOrigin = finalRow - rows
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[J", yOrigin+1)
	}
	return buf.Bytes(), yOrigin, fb, fullscreen
}

// signalLoop catches SIGINT/SIGTERM/SIGQUIT, restores the terminal, withdraws
// its own registration and re-raises the signal. A handler the consumer
// registered then gets it and decides; with none, the default action ends
// the process with the right status. Without this, a Ctrl-C delivered while
// the screen is up leaves the terminal in raw mode + cursor hidden.
//
// The channel is passed by value (not read off s.sigCh) so this goroutine
// never reads the field.
func (s *Screen) signalLoop(ch chan os.Signal) {
	for sig := range ch {
		if (sig == syscall.SIGINT || sig == syscall.SIGQUIT) && s.isSuspended() {
			// Typed at the child that has the terminal, but sent to the whole
			// foreground process group.
			continue
		}
		s.cleanup()
		s.stopSignal(ch)
		s.raiseSignal(sig)
		return
	}
}

func (s *Screen) isSuspended() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.suspended
}

// cleanup restores the terminal to its pre-Init state. Idempotent: safe to
// call from both Fini and the signal goroutine. Mode comes from the
// fullscreen flag pinned at Init (alt-screen needs rmcup; inline clears its
// region).
func (s *Screen) cleanup() {
	s.cleanupOnce.Do(func() {
		// Hold the screen lock so the restore sequence can't interleave with
		// a concurrent Show/Sync mid-write (the signal path calls cleanup
		// from its own goroutine while a draw may be in flight).
		s.mu.Lock()
		defer s.mu.Unlock()
		s.done = true
		if s.suspended {
			// Suspend already handed the terminal back.
			return
		}
		s.handBack()
	})
}

// handBack undoes the terminal state takeOver set up: paste and mouse mode,
// the cursor shape, the region or alt screen, raw mode. Caller holds mu.
// Without a grid nothing was drawn, so nothing is written: a signal queued
// while a failed Init withdraws its registration still runs cleanup.
func (s *Screen) handBack() {
	if s.fb != nil {
		if s.paste {
			s.out.Write([]byte(disablePaste))
		}
		if s.mouse != 0 {
			s.out.Write([]byte(mouseOff))
			s.mouseDown, s.mouseHeld = false, false
		}
		if s.cursorStyle != tcell.CursorStyleDefault {
			s.out.Write([]byte(cursorStyleSeq(tcell.CursorStyleDefault)))
		}
		s.out.Write(finiSequence(s.fullscreen, s.yOrigin))
		if s.partialCol > 0 {
			fmt.Fprintf(s.out, "\x1b[%d;%dH", s.yOrigin, s.partialCol)
		}
		if s.mouseUsed {
			// Two readers could split a report between them. A source that is
			// no waiter isn't a terminal: there is nothing to discard, and its
			// Read may block for ever.
			if _, ok := s.input.(waiter); ok {
				s.stopReader()
			}
			s.discardInput()
			s.mouseUsed = false
		}
	}
	if s.restore != nil {
		s.restore()
		s.restore = nil
	}
}

// takeOver sets the terminal up for drawing: raw mode is already entered by
// the caller; this lays out the region for the current size and cursor
// position, applies paste and mouse mode and the cursor shape, and installs or
// invalidates the grid. Caller holds mu, and has set pending.
func (s *Screen) takeOver(termW, termH, cursorRow, cursorCol int) {
	if cursorCol-1 <= len(s.pending) {
		// Nothing left of the cursor but the echo of the type-ahead, which is
		// about to be replayed: the line is free.
		cursorCol = 1
	}
	out, yOrigin, fb, fullscreen := initSequence(s.height, termW, termH, cursorRow, cursorCol)
	s.yOrigin = yOrigin
	s.fullscreen = fullscreen
	s.partialCol = 0
	if !fullscreen && cursorCol > 1 && cursorCol < termW {
		s.partialCol = cursorCol
	}
	if s.fb != nil && s.fb.width == fb.width && s.fb.height == fb.height {
		// Same grid: keep the back buffer, forget what the terminal showed.
		s.fb.invalidate()
	} else {
		s.fb = fb
	}
	s.out.Write(out)
	s.cursorVisible = false
	if s.paste {
		s.out.Write([]byte(enablePaste))
	}
	if s.mouse != 0 {
		s.out.Write([]byte(mouseOn(s.mouse)))
		s.mouseUsed = true
	}
	if s.cursorStyle != tcell.CursorStyleDefault {
		s.out.Write([]byte(cursorStyleSeq(s.cursorStyle)))
	}
}

// Suspend hands the terminal back -- region cleared or alt screen left, raw
// mode restored, input stopped -- while keeping the Screen and its buffers,
// so a child process (an editor, a pager) can use the terminal, or the
// process can stop itself with SIGTSTP. Drawing calls are dropped until
// Resume. Errors when the screen is not running or already suspended.
//
// SIGINT and SIGQUIT do nothing to the screen or the process while suspended,
// so a ctrl-c typed at the child ends only the child. A handler of your own
// still gets them.
//
// The whole call runs under mu, including the wait for the reader: cleanup
// takes the suspended flag to mean the terminal is already handed back, so
// a signal must not get between setting it and the hand-back. readLoop
// never takes mu, so waiting for it under the lock cannot deadlock.
func (s *Screen) Suspend() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != phaseRunning || s.done {
		return errors.New("litescreen: Suspend when not running")
	}
	if s.suspended {
		return errors.New("litescreen: Suspend called twice")
	}
	s.suspended = true
	s.stopReader()
	s.handBack()
	return nil
}

// Resume takes the terminal again after Suspend: raw mode, a fresh layout
// from the current size and cursor row (an inline region is re-anchored,
// since the child left output behind), input restarted with any type-ahead
// replayed. The next Show repaints everything from the back buffer. If the
// terminal changed size meanwhile a resize event is delivered. Errors when
// the screen is not suspended, or raw mode cannot be entered (the screen
// stays suspended).
//
// Under mu from the guard to the reader start, for the reason given on
// Suspend: once raw mode is entered the screen holds something cleanup
// would have to undo, and cleanup only knows that once suspended is clear.
func (s *Screen) Resume() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.suspended || s.done {
		return errors.New("litescreen: Resume when not suspended")
	}

	restore, err := s.enterRaw()
	if err != nil {
		return fmt.Errorf("raw mode: %w", err)
	}
	w, termH := s.getSize()
	cursorRow, cursorCol, pending := s.queryCursor()

	s.restore = restore
	s.pending = pending
	prevW, prevH := s.fb.width, s.fb.height
	s.takeOver(w, termH, cursorRow, cursorCol)
	resized := s.fb.width != prevW || s.fb.height != prevH
	s.suspended = false

	s.startReader()
	if resized {
		select {
		case s.winch <- syscall.SIGWINCH:
		default:
		}
	}
	return nil
}

// startReader runs readLoop in its own goroutine, feeding bytesCh. A source
// that already hit EOF is not restarted: bytesCh is closed.
func (s *Screen) startReader() {
	if s.inputEOF {
		return
	}
	s.readStop = make(chan struct{})
	s.readDone = make(chan struct{})
	go func() {
		defer close(s.readDone)
		s.readLoop(s.bytesCh, s.readStop)
	}()
}

// stopReader stops readLoop and waits for it to exit. No-op when it is not
// running.
func (s *Screen) stopReader() {
	if s.readStop == nil {
		return
	}
	close(s.readStop)
	if w, ok := s.input.(waiter); ok {
		w.wake()
	}
	<-s.readDone
	s.readStop = nil
}

// finiSequence is the pure-byte composition for Fini. Fullscreen leaves the
// alt-screen; inline clears the region starting at yOrigin. The mode is an
// explicit parameter -- yOrigin alone is ambiguous, since an inline region
// anchored at the terminal's top row also has yOrigin == 0.
//
// Both variants lead with ESU so we can never hand the terminal back sitting
// inside a synchronized update: a frame whose write was cut short would
// otherwise leave the display frozen until the terminal's own BSU timeout
// fires. Eight bytes at exit against a stuck terminal is a trade worth making.
func finiSequence(fullscreen bool, yOrigin int) []byte {
	if fullscreen {
		return []byte(endFrame + "\x1b[m\x1b[?25h\x1b[?1049l")
	}
	return fmt.Appendf(nil, endFrame+"\x1b[m\x1b[%d;1H\x1b[J\x1b[?25h", yOrigin+1)
}

// Fini restores the terminal (modes, raw state, the region or the alt
// screen), stops the goroutines and closes the tty handles. Safe to call more
// than once, and before Init, where it only releases the handles.
//
// Idempotent via finiOnce. We don't nil channel fields so that concurrent
// reads in ChannelEvents (e.g. `winch := s.winch`) stay race-free: close()
// on a channel doesn't mutate the field pointer, only the channel state.
// Without finiOnce, calling Fini twice would double-close.
func (s *Screen) Fini() {
	s.finiOnce.Do(func() {
		s.mu.Lock()
		phase := s.phase
		s.phase = phaseFinished
		s.mu.Unlock()
		switch phase {
		case phaseNew:
			// Never initialised: no terminal state to restore, only the fds
			// opened at construction to release.
			s.closeIO()
			return
		case phaseFinished:
			return
		}

		s.cleanup()

		close(s.finished)
		if s.winch != nil {
			s.stopSignal(s.winch)
			close(s.winch)
		}
		if s.sigCh != nil {
			s.stopSignal(s.sigCh)
			close(s.sigCh)
		}
		// stop readLoop before closing fds (see readLoop)
		s.stopReader()
		if !s.inputEOF {
			close(s.bytesCh)
		}
		s.closeIO()
	})
}

// Size returns the grid dimensions: the region's rows and the terminal's
// columns. Zero before Init.
func (s *Screen) Size() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fb == nil {
		return 0, 0
	}
	return s.fb.width, s.fb.height
}

// Clear blanks the back buffer; the next Show draws the blank cells.
func (s *Screen) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fb == nil {
		return
	}
	s.fb.clear()
}

// SetContent writes one character to the back buffer: mainc is its first rune
// and combc the rest of its grapheme cluster, if any (see package grapheme). A
// wide character also covers the cell to its right. Out-of-range coordinates are
// ignored, as are calls before Init.
func (s *Screen) SetContent(x, y int, mainc rune, combc []rune, style tcell.Style) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fb == nil {
		return
	}
	s.fb.set(x, y, liteCell{mainc: mainc, combc: combc, style: style})
}

// ShowCursor places the cursor at (x, y) on the next Show. Coordinates
// outside the grid hide it instead, so ShowCursor(-1, -1) reads as "no
// cursor", the same as in tcell.
func (s *Screen) ShowCursor(x, y int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursorX, s.cursorY = x, y
	s.cursorVisible = true
}

// HideCursor hides the cursor on the next Show.
func (s *Screen) HideCursor() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cursorVisible = false
}

// Bracketed paste mode: the terminal wraps pasted text in CSI 200~ and
// CSI 201~, which ChannelEvents delivers as tcell.EventPaste around the keys
// of the text.
const (
	enablePaste  = "\x1b[?2004h"
	disablePaste = "\x1b[?2004l"
)

// EnablePaste turns bracketed paste mode on. Before Init the request is
// remembered and applied by Init; Fini turns the mode off again.
func (s *Screen) EnablePaste() {
	s.setPaste(true, enablePaste)
}

// DisablePaste turns bracketed paste mode off.
func (s *Screen) DisablePaste() {
	s.setPaste(false, disablePaste)
}

func (s *Screen) setPaste(on bool, seq string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.paste == on {
		return
	}
	s.paste = on
	s.writeIfLive(seq)
}

// live reports whether the screen owns the terminal. Caller holds mu.
func (s *Screen) live() bool { return s.fb != nil && !s.done && !s.suspended }

// writeIfLive sends seq while the screen owns the terminal. A mode set before
// Init or while suspended is applied by takeOver instead.
// Caller holds mu.
func (s *Screen) writeIfLive(seq string) {
	if s.live() {
		s.out.Write([]byte(seq))
	}
}

// cursorShown reports whether the next frame shows the cursor: wanted, and
// inside the grid as it is now. Checked at flush time rather than in
// ShowCursor because a resize can move the edge after the position was set.
func (s *Screen) cursorShown() bool {
	return s.cursorVisible &&
		s.cursorX >= 0 && s.cursorX < s.fb.width &&
		s.cursorY >= 0 && s.cursorY < s.fb.height
}

// Show emits the difference between the last frame and the back buffer.
// Nothing is written before Init or after Fini.
func (s *Screen) Show() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fb == nil || s.done || s.suspended {
		return
	}
	buf := bufPool.Get().(*bytes.Buffer)
	defer bufPool.Put(buf)
	buf.Reset()
	s.fb.flushTo(buf, s.yOrigin, s.cursorX, s.cursorY, s.cursorShown())
	// A no-op frame emits nothing; skip the write rather than syscall with an
	// empty slice. Consumers that redraw on a timer make this the common case.
	if buf.Len() > 0 {
		s.out.Write(buf.Bytes())
	}
}

// Sync forces a full repaint: every back-buffer cell is re-emitted regardless
// of whether the diff thinks it changed. Used to recover from external writes
// to the terminal (e.g. a sibling process writing to stderr while the screen
// is up -- `find ~ 2>&1 | ff` style tearing). No explicit clear is emitted:
// re-emitting every cell of the grid paints over whatever landed in the
// region. Cost is a few KB of ANSI per call (full grid + SGR) vs. O(diff)
// for Show; cheap enough to call on a timer.
func (s *Screen) Sync() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fb == nil || s.done || s.suspended {
		return
	}
	// Sentinel every front cell so flush's diff treats every back cell as
	// changed and re-emits it.
	s.fb.invalidate()
	buf := bufPool.Get().(*bytes.Buffer)
	defer bufPool.Put(buf)
	buf.Reset()
	// pre-size for worst-case full repaint (~10 bytes/cell); Grow is a no-op
	// once the pooled buffer is already large enough
	buf.Grow(s.fb.width*s.fb.height*10 + 64)
	s.fb.flushTo(buf, s.yOrigin, s.cursorX, s.cursorY, s.cursorShown())
	s.out.Write(buf.Bytes())
}

func cellEqual(a, b liteCell) bool {
	if a.mainc != b.mainc || a.style != b.style || len(a.combc) != len(b.combc) {
		return false
	}
	for i := range a.combc {
		if a.combc[i] != b.combc[i] {
			return false
		}
	}
	return true
}

// ChannelEvents reads from /dev/tty in raw mode, parses keystrokes and
// SIGWINCH, and emits tcell events on out. Stops when quit closes, Fini runs
// or input EOFs. The parser handles UTF-8 multibyte runes, control bytes, and the
// CSI/SS3 escape sequences listed in the package doc.
func (s *Screen) ChannelEvents(out chan<- tcell.Event, quit <-chan struct{}) {
	// don't close out on exit, unlike tcell: a receive loop that doesn't check
	// ok would spin on the closed channel. readLoop is already started in Init.
	bytesCh := s.bytesCh
	winch := s.winch
	finished := s.finished

	for {
		select {
		case <-quit:
			return
		case _, ok := <-winch:
			// Fini closes winch; a closed channel is always ready, so without
			// the ok check this case would loop, resizing against closed fds
			// and fabricating resize events nobody drains.
			if !ok {
				return
			}
			w, h := s.handleResize()
			select {
			case out <- tcell.NewEventResize(w, h):
			case <-quit:
				return
			case <-finished:
				return
			}
		case b, ok := <-bytesCh:
			if !ok {
				return
			}
			ev := parseEvent(b, bytesCh)
			if m, ok := ev.(*tcell.EventMouse); ok {
				ev = s.locateMouse(m)
			}
			if ev != nil {
				select {
				case out <- ev:
				case <-quit:
					return
				case <-finished:
					return
				}
			}
		}
	}
}

// readLoop reads input bytes off s.input and forwards them to out. It MUST
// exit when stop closes; otherwise on darwin a stranded blocking
// syscall.Read on the closed /dev/tty fd later steals input bytes (DSR
// responses, keystrokes) from the next Screen that opens /dev/tty. On EOF
// or a read error it closes out, which ends ChannelEvents; on stop it leaves
// out open so a later Resume can carry on feeding it.
//
// The polling+stop pattern is uniform across input types: the inputSource
// is responsible for whatever setup makes errNoData possible (production:
// SetNonblock(fd) + raw syscall.Read; tests: any io.Reader, with a fake
// inputSource if EAGAIN simulation is wanted).
func (s *Screen) readLoop(out chan<- byte, stop <-chan struct{}) {
	eof := func() {
		s.inputEOF = true
		close(out)
	}

	// Replay type-ahead captured by Init or Resume ahead of live input, so
	// keystrokes typed before the screen was ready reach the consumer rather
	// than being lost. Ordered first because they were typed first.
	for _, b := range s.pending {
		select {
		case out <- b:
		case <-stop:
			return
		}
	}
	s.pending = nil

	if err := s.input.setup(); err != nil {
		eof()
		return
	}
	defer s.input.teardown()

	buf := make([]byte, 64)
	for {
		select {
		case <-stop:
			return
		default:
		}
		n, err := s.input.read(buf)
		if n > 0 {
			for i := range n {
				select {
				case out <- buf[i]:
				case <-stop:
					return
				}
			}
			continue
		}
		if errors.Is(err, errNoData) {
			if w, ok := s.input.(waiter); ok {
				w.wait(waitTimeout)
				continue
			}
			select {
			case <-stop:
				return
			case <-time.After(pollInterval):
			}
			continue
		}
		// EOF or any other error: this source is finished.
		eof()
		return
	}
}

func (s *Screen) handleResize() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || s.suspended {
		// A SIGWINCH delivered between cleanup and ChannelEvents noticing it
		// should stop, or while suspended, must not redraw a region we have
		// handed back. Resume measures again.
		return s.fb.width, s.fb.height
	}
	w, termH := s.getSize()
	out, yOrigin, rows := resizeSequence(s.height, w, termH, s.fb.width, s.yOrigin, s.fullscreen)
	s.yOrigin = yOrigin
	s.partialCol = 0
	s.out.Write(out)
	s.fb.resize(w, rows)
	return w, rows
}

// resizeSequence is the pure-byte composition for handleResize. Given the
// height policy, new terminal size, previous framebuf width, previous
// yOrigin (so a mid-screen anchor survives a spurious SIGWINCH), and the
// render mode pinned at Init, returns the byte stream + new yOrigin + new
// region row count.
//
// The mode never flips mid-run: a fullscreen region stays in the alt screen
// (spanning however many rows the terminal now has), and an inline region
// stays on the main screen with its rows clamped to the terminal height.
// Re-deriving the mode from resolveHeight here would flip it without the
// matching alt-screen enter/leave, desynchronising Fini's cleanup.
func resizeSequence(height, termW, termH, prevWidth, prevYOrigin int, fullscreen bool) (out []byte, yOrigin, rows int) {
	rows, _ = resolveHeight(height, termH)
	var buf bytes.Buffer
	if fullscreen {
		rows = termH
		yOrigin = 0
		buf.WriteString("\x1b[2J\x1b[H")
	} else {
		yOrigin = prevYOrigin
		if yOrigin < 0 || yOrigin+rows > termH {
			yOrigin = termH - rows
		}
		if termW < prevWidth {
			// Narrowing reflows previous region rows into more visual
			// lines that scroll up past yOrigin, leaving wrapped tails
			// above it. We can't clear them precisely without knowing how
			// much wrap happened, so wipe the entire visible viewport.
			// Scrollback is untouched: earlier output stays scrollable.
			buf.WriteString("\x1b[2J")
		}
		fmt.Fprintf(&buf, "\x1b[%d;1H\x1b[J", yOrigin+1)
	}
	return buf.Bytes(), yOrigin, rows
}

const escTimeout = 50 * time.Millisecond

// resetEscTimer stops t, drains any already-fired tick (safe per time.Timer
// docs), and resets to escTimeout. Used between bytes in multi-byte sequences.
func resetEscTimer(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
	t.Reset(escTimeout)
}

// parseEvent consumes b plus any follow-up bytes needed to form a complete
// event, and returns it. May read additional bytes from ch (for escape
// sequences and UTF-8 continuation bytes). Returns nil if the bytes don't
// form a recognized event.
func parseEvent(b byte, ch <-chan byte) tcell.Event {
	alt := false
	for {
		var ev tcell.Event
		next, prefix := none, false
		switch {
		case b == 0x1b:
			ev, next, prefix = parseEscape(ch)
		case b >= 0x80:
			ev, next = parseUTF8(b, ch)
		default:
			ev = asciiEvent(b)
		}
		if next == none {
			if alt {
				return withAlt(ev)
			}
			return ev
		}
		b, alt = byte(next), prefix
	}
}

// The parsers of longer sequences return an event, or the byte to go on from
// when a sequence is cut off or the ESC was only Alt. none is no such byte.
const none = -1

func asciiEvent(b byte) tcell.Event {
	switch {
	case b == 0x7f:
		return tcell.NewEventKey(tcell.KeyBackspace2, 0, tcell.ModNone)
	case b < 0x20:
		return controlByteEvent(b)
	}
	return tcell.NewEventKey(tcell.KeyRune, rune(b), tcell.ModNone)
}

// controlByteEvent maps an ASCII control byte (0x00-0x1F) to a tcell event,
// the way tcell's own input layer does. Naming gotcha: tcell's KeyCtrlSpace,
// KeyCtrlA..KeyCtrlZ, KeyCtrlBackslash, KeyCtrlRightSq, KeyCtrlCarat and
// KeyCtrlUnderscore live at 64 plus the byte value, NOT at the byte values
// themselves -- those are KeyNUL..KeyUS (KeyETX, KeyFS, etc), which tcell never
// reports. Consumers switch on KeyCtrlC, so byte 0x03 must produce that
// constant, not Key(3). The "directly typeable" specials (Backspace, Tab,
// Enter, Esc) keep their byte-valued aliases since consumers switch on those
// names.
func controlByteEvent(b byte) tcell.Event {
	switch b {
	case 0x08:
		return tcell.NewEventKey(tcell.KeyBackspace, 0, tcell.ModNone)
	case 0x09:
		return tcell.NewEventKey(tcell.KeyTab, 0, tcell.ModNone)
	case 0x0d:
		return tcell.NewEventKey(tcell.KeyEnter, 0, tcell.ModNone)
	case 0x1b:
		return tcell.NewEventKey(tcell.KeyEsc, 0, tcell.ModNone)
	}
	// NewEventKey fills in the lowercase letter as the rune for
	// KeyCtrlA..KeyCtrlZ; Ctrl-Space and the 0x1c-0x1f keys carry none.
	return tcell.NewEventKey(tcell.KeyCtrlSpace+tcell.Key(b), 0, tcell.ModCtrl)
}

// parseEscape reads what follows an ESC. prefix is true when the ESC was Alt held
// with the key that starts at next.
func parseEscape(ch <-chan byte) (ev tcell.Event, next int, prefix bool) {
	// After ESC, wait briefly for follow-up bytes. If none, it's a bare ESC.
	timer := time.NewTimer(escTimeout)
	defer timer.Stop()

	var b byte
	select {
	case <-timer.C:
		return tcell.NewEventKey(tcell.KeyEsc, 0, tcell.ModNone), none, false
	case bb, ok := <-ch:
		if !ok {
			return tcell.NewEventKey(tcell.KeyEsc, 0, tcell.ModNone), none, false
		}
		b = bb
	}

	switch b {
	case '[':
		ev, next = parseCSI(ch)
		return ev, next, false
	case 'O':
		ev, next = parseSS3(ch)
		return ev, next, false
	}
	// Any other byte after ESC is a key with Alt held: ESC x is Alt-x, and
	// ESC ahead of a whole sequence (ESC ESC [ A) is that key with Alt.
	return nil, int(b), true
}

// withAlt adds the Alt modifier to a key event; nil and non-key events pass
// through unchanged.
func withAlt(ev tcell.Event) tcell.Event {
	ek, ok := ev.(*tcell.EventKey)
	if !ok {
		return ev
	}
	return tcell.NewEventKey(ek.Key(), ek.Rune(), ek.Modifiers()|tcell.ModAlt)
}

// parseCSI reads bytes after "ESC [" until a final byte (0x40-0x7e) and
// returns the tcell event they stand for. Recognised: arrows, Home, End, PgUp, PgDn,
// Insert, Delete, F1-F12, paste markers and mouse reports. With nothing after
// it, "ESC [" is Alt-[.
func parseCSI(ch <-chan byte) (ev tcell.Event, next int) {
	var params []byte
	cut := func() tcell.Event {
		if len(params) == 0 {
			return tcell.NewEventKey(tcell.KeyRune, '[', tcell.ModAlt)
		}
		return nil
	}
	timer := time.NewTimer(escTimeout)
	defer timer.Stop()

	for {
		select {
		case <-timer.C:
			return cut(), none
		case b, ok := <-ch:
			if !ok {
				return cut(), none
			}
			if b == 0x1b { // cut off by the next sequence
				return nil, 0x1b
			}
			if b >= 0x40 && b <= 0x7e {
				return mapCSI(string(params), b), none
			}
			params = append(params, b)
			// Reset the timer for the next byte; CSI sequences arrive
			// contiguously so any gap means the sequence is malformed.
			resetEscTimer(timer)
		}
	}
}

func mapCSI(params string, final byte) tcell.Event {
	if report, ok := strings.CutPrefix(params, "<"); ok && (final == 'M' || final == 'm') {
		return parseMouse(report, final)
	}
	// xterm encodes modifiers as a second parameter: "1;<mod>" before the
	// letter finals (the 1 is a placeholder), "<key>;<mod>" before '~'.
	// Codes: 2=shift, 3=alt, 4=shift+alt, 5=ctrl, 6=shift+ctrl, 7=alt+ctrl,
	// 8=all.
	mod := tcell.ModNone
	if key, modStr, ok := strings.Cut(params, ";"); ok {
		params = key
		switch modStr {
		case "2":
			mod = tcell.ModShift
		case "3":
			mod = tcell.ModAlt
		case "4":
			mod = tcell.ModShift | tcell.ModAlt
		case "5":
			mod = tcell.ModCtrl
		case "6":
			mod = tcell.ModShift | tcell.ModCtrl
		case "7":
			mod = tcell.ModAlt | tcell.ModCtrl
		case "8":
			mod = tcell.ModShift | tcell.ModAlt | tcell.ModCtrl
		}
	}
	switch final {
	case 'A':
		return tcell.NewEventKey(tcell.KeyUp, 0, mod)
	case 'B':
		return tcell.NewEventKey(tcell.KeyDown, 0, mod)
	case 'C':
		return tcell.NewEventKey(tcell.KeyRight, 0, mod)
	case 'D':
		return tcell.NewEventKey(tcell.KeyLeft, 0, mod)
	case 'H':
		return tcell.NewEventKey(tcell.KeyHome, 0, mod)
	case 'F':
		return tcell.NewEventKey(tcell.KeyEnd, 0, mod)
	case 'Z':
		return tcell.NewEventKey(tcell.KeyBacktab, 0, tcell.ModShift)
	case 'P', 'Q', 'R', 'S':
		// Only the bare form and the xterm "1;<mod>" form are F1-F4. A
		// cursor-position report (CSI <row>;<col> R) must not become F3,
		// and row 1 column 1 looks exactly like "1;1" with no modifier.
		if params != "" && (params != "1" || mod == tcell.ModNone) {
			return nil
		}
		return tcell.NewEventKey(tcell.KeyF1+tcell.Key(final-'P'), 0, mod)
	case '~':
		switch params {
		case "200":
			return tcell.NewEventPaste(true)
		case "201":
			return tcell.NewEventPaste(false)
		}
		if key, ok := tildeKeys[params]; ok {
			return tcell.NewEventKey(key, 0, mod)
		}
	}
	return nil
}

// tildeKeys maps the parameter of a CSI <n>~ sequence to its key: the vt220
// editing keys and the function keys, with 16 and 22 unassigned.
var tildeKeys = map[string]tcell.Key{
	"1": tcell.KeyHome, "2": tcell.KeyInsert, "3": tcell.KeyDelete, "4": tcell.KeyEnd,
	"5": tcell.KeyPgUp, "6": tcell.KeyPgDn, "7": tcell.KeyHome, "8": tcell.KeyEnd,
	"11": tcell.KeyF1, "12": tcell.KeyF2, "13": tcell.KeyF3, "14": tcell.KeyF4, "15": tcell.KeyF5,
	"17": tcell.KeyF6, "18": tcell.KeyF7, "19": tcell.KeyF8, "20": tcell.KeyF9, "21": tcell.KeyF10,
	"23": tcell.KeyF11, "24": tcell.KeyF12,
}

// parseSS3 handles "ESC O X" sequences. tmux, emacs, and some terminal
// configs emit SS3-form arrow keys (\x1bOA etc.) instead of the more common
// CSI form (\x1b[A). Both must work, so we map the same final bytes here as
// in parseCSI. F1-F4 arrive this way in application keypad mode. With nothing
// after it, "ESC O" is Alt-O.
func parseSS3(ch <-chan byte) (ev tcell.Event, next int) {
	altO := tcell.NewEventKey(tcell.KeyRune, 'O', tcell.ModAlt)
	timer := time.NewTimer(escTimeout)
	defer timer.Stop()
	select {
	case <-timer.C:
		return altO, none
	case b, ok := <-ch:
		if !ok {
			return altO, none
		}
		switch b {
		case 0x1b: // cut off by the next sequence
			return nil, 0x1b
		case 'A':
			return tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone), none
		case 'B':
			return tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone), none
		case 'C':
			return tcell.NewEventKey(tcell.KeyRight, 0, tcell.ModNone), none
		case 'D':
			return tcell.NewEventKey(tcell.KeyLeft, 0, tcell.ModNone), none
		case 'H':
			return tcell.NewEventKey(tcell.KeyHome, 0, tcell.ModNone), none
		case 'F':
			return tcell.NewEventKey(tcell.KeyEnd, 0, tcell.ModNone), none
		case 'P', 'Q', 'R', 'S':
			return tcell.NewEventKey(tcell.KeyF1+tcell.Key(b-'P'), 0, tcell.ModNone), none
		}
	}
	return nil, none
}

// parseUTF8 collects continuation bytes for a multibyte rune.
func parseUTF8(lead byte, ch <-chan byte) (ev tcell.Event, next int) {
	want := utf8ContinuationCount(lead)
	if want == 0 {
		return nil, none
	}
	buf := []byte{lead}
	timer := time.NewTimer(escTimeout)
	defer timer.Stop()

	for range want {
		select {
		case <-timer.C:
			return nil, none
		case b, ok := <-ch:
			if !ok {
				return nil, none
			}
			if b&0xc0 != 0x80 { // broken off, b starts something new
				return nil, int(b)
			}
			buf = append(buf, b)
		}
		resetEscTimer(timer)
	}
	r, size := utf8.DecodeRune(buf)
	if size != len(buf) {
		return nil, none
	}
	return tcell.NewEventKey(tcell.KeyRune, r, tcell.ModNone), none
}

// utf8ContinuationCount returns how many continuation bytes follow the lead
// byte b. 0 for invalid leads.
func utf8ContinuationCount(b byte) int {
	switch {
	case b&0xe0 == 0xc0:
		return 1
	case b&0xf0 == 0xe0:
		return 2
	case b&0xf8 == 0xf0:
		return 3
	}
	return 0
}
