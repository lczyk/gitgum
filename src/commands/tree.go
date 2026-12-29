package commands

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/gitgum/src/litescreen"
	"github.com/lczyk/gitgum/src/litescreen/ansi"
	"github.com/lczyk/gitgum/src/litescreen/grapheme"
)

type TreeCommand struct {
	cmdIO
	Count   commitCount    `short:"n" long:"max-count" value-name:"N" description:"show the newest N commits across all branches, -1 for all (default 20)"`
	Reverse bool           `long:"reverse" short:"r" description:"newest-first output (useful in watch mode)"`
	Watch   *watchInterval `long:"watch" short:"w" optional:"yes" optional-value:"2" value-name:"INTERVAL" description:"watch mode: redraw every INTERVAL, attached as -w5 or --watch=500ms (default 2s, min 1s)"`
}

// commitCount is the value of -n: how many commits to show, or -1 for all.
// The zero value is an unset flag.
type commitCount int

// defaultTreeCount is how many commits a tree shows when -n is not given:
// about a screenful, so the checked-out commit stays in view.
const defaultTreeCount = 20

// UnmarshalFlag refuses what -n cannot mean, so a bad count is a usage error
// like any other malformed flag.
func (c *commitCount) UnmarshalFlag(value string) error {
	n, err := strconv.Atoi(value)
	if err != nil || n == 0 || n < -1 {
		return fmt.Errorf("want a number of commits, or -1 for all, got %q", value)
	}
	*c = commitCount(n)
	return nil
}

// maxCount is the commit limit to hand git, where 0 means none.
func (t *TreeCommand) maxCount() int {
	switch {
	case t.Count == 0:
		return defaultTreeCount
	case t.Count < 0:
		return 0
	}
	return int(t.Count)
}

func (t *TreeCommand) Execute(args []string) error {
	if err := t.repo().CheckInRepo(); err != nil {
		return err
	}
	if t.Watch == nil {
		return t.renderNative(t.out(), t.maxCount())
	}
	return t.runWatch(t.maxCount())
}

func (t *TreeCommand) runWatch(maxCount int) error {
	if !stdoutIsTTY() {
		return errors.New("--watch requires a tty")
	}
	interval := *t.Watch

	scr, err := litescreen.New(0)
	if err != nil {
		return fmt.Errorf("init screen: %w", err)
	}
	if err := scr.Init(); err != nil {
		return fmt.Errorf("init screen: %w", err)
	}
	defer scr.Fini()
	scr.EnableMouse(tcell.MouseButtonEvents)

	events := make(chan tcell.Event)
	quit := make(chan struct{})
	go scr.ChannelEvents(events, quit)
	defer close(quit)

	tick := time.NewTicker(time.Duration(interval))
	defer tick.Stop()

	const fullRefreshEvery = 60 * time.Second
	var (
		cachedRefs   string
		cachedLines  []string
		cachedAt     time.Time
		cachedErr    error
		forceRender  = true
		scrollOffset = 0
		tailMode     = t.startsAtTail()
	)

	refreshCache := func() {
		refs, refsErr := t.snapshotRefs()
		stale := time.Since(cachedAt) > fullRefreshEvery
		if forceRender || stale || refsErr != nil || refs != cachedRefs {
			var treeBuf bytes.Buffer
			cachedErr = t.renderNative(&treeBuf, maxCount)
			body := strings.Trim(treeBuf.String(), "\n")
			if body == "" {
				cachedLines = nil
			} else {
				cachedLines = strings.Split(body, "\n")
			}
			cachedRefs = refs
			cachedAt = time.Now()
			forceRender = false
		}
	}

	frame := newWatchFrame(scr)
	redraw := func() {
		frame.Begin()
		frame.Header(interval, "interval", "j/k g/G scroll, q exit")
		frame.Body(cachedLines, &scrollOffset, &tailMode, cachedErr)
		frame.End()
	}

	refreshCache()
	redraw()
	for {
		select {
		case <-tick.C:
			refreshCache()
			redraw()
		case ev := <-events:
			switch ev := ev.(type) {
			case *tcell.EventResize:
				redraw()
			case *tcell.EventMouse:
				if handleWatchWheel(ev, &scrollOffset, &tailMode) {
					redraw()
				}
			case *tcell.EventKey:
				_, h := scr.Size()
				if !handleWatchKey(ev, &scrollOffset, &tailMode, h) {
					return nil
				}
				redraw()
			}
		}
	}
}

// startsAtTail reports whether the watch view opens pinned to its last rows.
// It opens on the newest commits either way: those are the last rows by
// default and the first ones under --reverse.
func (t *TreeCommand) startsAtTail() bool {
	return !t.Reverse
}

// handleWatchKey applies a key event to the watch-mode scroll state.
// Returns false when the key requests exit. screenH is the current screen
// height; used for page-size math.
func handleWatchKey(ev *tcell.EventKey, scrollOffset *int, tailMode *bool, screenH int) bool {
	page := max(screenH-2, 1) // leave one line of context on page nav
	switch {
	case ev.Key() == tcell.KeyCtrlC, ev.Key() == tcell.KeyEscape, ev.Rune() == 'q':
		return false
	case ev.Rune() == 'j', ev.Key() == tcell.KeyDown:
		*scrollOffset++
		*tailMode = false
	case ev.Rune() == 'k', ev.Key() == tcell.KeyUp:
		*scrollOffset--
		*tailMode = false
	case ev.Rune() == 'g', ev.Key() == tcell.KeyHome:
		*scrollOffset = 0
		*tailMode = false
	case ev.Rune() == 'G', ev.Key() == tcell.KeyEnd:
		*tailMode = true
	case ev.Key() == tcell.KeyPgDn, ev.Key() == tcell.KeyCtrlD, ev.Rune() == ' ':
		*scrollOffset += page
		*tailMode = false
	case ev.Key() == tcell.KeyPgUp, ev.Key() == tcell.KeyCtrlU:
		*scrollOffset -= page
		*tailMode = false
	}
	return true
}

// wheelLines is how far one notch of the mouse wheel scrolls a watch view.
const wheelLines = 3

// handleWatchWheel applies a wheel event to the watch-mode scroll state.
// Returns false for other mouse events.
func handleWatchWheel(ev *tcell.EventMouse, scrollOffset *int, tailMode *bool) bool {
	switch {
	case ev.Buttons()&tcell.WheelUp != 0:
		*scrollOffset -= wheelLines
	case ev.Buttons()&tcell.WheelDown != 0:
		*scrollOffset += wheelLines
	default:
		return false
	}
	*tailMode = false
	return true
}

// writePlain writes a single-line string into the screen at (x0, y), clipping
// at the terminal width / height. No ansi parsing.
func writePlain(scr *litescreen.Screen, x0, y int, s string, style tcell.Style, w, h int) {
	if y < 0 || y >= h {
		return
	}
	x := x0
	for cluster, width := range grapheme.All(s) {
		if x >= w {
			break
		}
		r, combc := grapheme.Split(cluster)
		if width == 0 && !unicode.IsControl(r) {
			continue
		}
		scr.SetContent(x, y, r, combc, style)
		x += max(width, 1)
	}
}

// drawTruncIndicator paints a yellow `>` at (w-1, row) if any line in lines
// would exceed w display columns. Shared by --watch renderers (status,
// tree, diff) so users can see when content has been clipped at the right
// edge.
func drawTruncIndicator(scr *litescreen.Screen, row int, lines []string, w, h int) {
	if w <= 0 {
		return
	}
	for _, line := range lines {
		// the furthest column written, not where the line ends: a crlf file's
		// trailing \r puts that back at 0
		width := 0
		measure := func(x, _ int, r rune, combc []rune, _ tcell.Style) {
			width = max(width, x+max(grapheme.CellWidth(r, combc), 1))
		}
		ansi.WriteToScreen(measure, 0, 0, line, tcell.StyleDefault)
		if width > w {
			style := tcell.StyleDefault.Foreground(tcell.ColorYellow)
			writePlain(scr, w-1, row, ">", style, w, h)
			return
		}
	}
}

// writeAnsi writes a possibly-multiline ANSI-escaped string into the screen
// starting at (x0, y0), advancing newline-by-newline. Lines that exceed
// terminal width or height are clipped.
func writeAnsi(scr *litescreen.Screen, x0, y0 int, s string, base tcell.Style, w, h int) {
	set := func(x, y int, r rune, combc []rune, style tcell.Style) {
		if y < 0 || y >= h || x < 0 || x >= w {
			return
		}
		scr.SetContent(x, y, r, combc, style)
	}
	ansi.WriteToScreen(set, x0, y0, s, base)
}

// snapshotRefs returns a cheap fingerprint of all refs + HEAD, in one git
// call. Used to skip the full re-render when the repo hasn't changed.
func (t *TreeCommand) snapshotRefs() (string, error) {
	out, _, err := t.repo().Run("show-ref", "--head")
	return out, err
}
