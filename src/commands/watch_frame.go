package commands

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/gitgum/src/litescreen"
)

// watchInterval is the pause between two redraws of a --watch view.
type watchInterval time.Duration

// minWatchInterval is the fastest a watch redraws. Every redraw spawns git,
// and nothing on screen is worth reading faster than this.
const minWatchInterval = time.Second

// UnmarshalFlag reads the flag's value: a bare number of seconds ("2", "0.5")
// or a go duration ("500ms", "3s"). Anything under the minimum is raised to
// it rather than refused.
func (w *watchInterval) UnmarshalFlag(value string) error {
	var d time.Duration
	if secs, err := strconv.ParseFloat(value, 64); err == nil {
		if math.IsNaN(secs) || math.IsInf(secs, 0) {
			return fmt.Errorf("%q is not an interval", value)
		}
		d = time.Duration(secs * float64(time.Second))
	} else if d, err = time.ParseDuration(value); err != nil {
		return fmt.Errorf("want seconds or a duration like 500ms, got %q", value)
	}
	*w = watchInterval(max(d, minWatchInterval))
	return nil
}

// watchFrame renders the shared chrome for --watch modes: a dim
// `last update: ...` header on row 0, an optional caller-supplied extra
// row (used by `gg diff --watch` for its mode-tab strip), and a body
// region that scrolls / tails / shows errors and paints the right-edge
// truncation indicator.
//
// One frame instance is created per runWatch and reused across redraws;
// it holds the lastMaxOffset needed for tail-resume so callers don't
// have to thread that state themselves.
type watchFrame struct {
	scr           *litescreen.Screen
	w, h          int
	headerRows    int
	lastMaxOffset int
}

func newWatchFrame(scr *litescreen.Screen) *watchFrame {
	return &watchFrame{scr: scr}
}

// Begin starts a fresh redraw: re-reads the screen size and clears the
// surface. Call at the top of every redraw.
func (f *watchFrame) Begin() {
	f.w, f.h = f.scr.Size()
	f.scr.Clear()
	f.headerRows = 0
}

// End flushes the redraw to the terminal.
func (f *watchFrame) End() {
	f.scr.Show()
}

// Header paints row 0 with the canonical
// `last update: HH:MM:SS -- <interval> (<key-hints>)` line in dim.
// intervalLabel is an optional prefix before the formatted interval, e.g.
// "interval" for "interval 2.0s". Bumps the header-rows counter so Body
// knows where to start.
func (f *watchFrame) Header(interval watchInterval, intervalLabel, keyHints string) {
	dim := tcell.StyleDefault.Dim(true)
	ts := time.Now().Format("15:04:05")
	prefix := fmt.Sprintf("%.1fs", time.Duration(interval).Seconds())
	if intervalLabel != "" {
		prefix = intervalLabel + " " + prefix
	}
	header := fmt.Sprintf("last update: %s -- %s (%s)", ts, prefix, keyHints)
	writePlain(f.scr, 0, 0, header, dim, f.w, f.h)
	f.headerRows = 1
}

// ExtraRow lets the caller paint an additional top row (mode-specific
// chrome -- e.g. diff's tab strip). The callback receives the row index
// it should paint at. Bumps the header-rows counter.
func (f *watchFrame) ExtraRow(paint func(y int)) {
	paint(f.headerRows)
	f.headerRows++
}

// Body paints the visible window of lines starting at the first row
// below the header. Handles the error branch (red one-liner), tail
// mode (clamping scrollOffset to the bottom, auto-resuming tail when
// the user scrolls back past the previous bottom), and the right-edge
// truncation indicator. Mutates *scrollOffset and *tailMode in place.
func (f *watchFrame) Body(lines []string, scrollOffset *int, tailMode *bool, cachedErr error) {
	bodyTop := f.headerRows
	visible := max(f.h-bodyTop, 0)

	if cachedErr != nil {
		errStyle := tcell.StyleDefault.Foreground(tcell.PaletteColor(1))
		writePlain(f.scr, 0, bodyTop, "git error: "+cachedErr.Error(), errStyle, f.w, f.h)
		return
	}

	maxOffset := max(len(lines)-visible, 0)
	// tail-resume: if the user scrolled past the prior bottom (e.g. new
	// content arrived while they were at the old bottom), snap back into
	// tail mode so the latest content stays visible. Only once there is
	// something to scroll -- with content that fits, lastMaxOffset is 0 and
	// every offset passes, silently re-arming tail so a `g` pressed now gets
	// undone the moment the content outgrows the screen.
	if !*tailMode && f.lastMaxOffset > 0 && *scrollOffset >= f.lastMaxOffset {
		*tailMode = true
	}
	if *tailMode {
		*scrollOffset = maxOffset
	}
	*scrollOffset = max(0, min(*scrollOffset, maxOffset))
	f.lastMaxOffset = maxOffset

	end := min(*scrollOffset+visible, len(lines))
	visibleLines := lines[*scrollOffset:end]
	for i, line := range visibleLines {
		writeAnsi(f.scr, 0, bodyTop+i, line, tcell.StyleDefault, f.w, f.h)
	}
	drawTruncIndicator(f.scr, 0, visibleLines, f.w, f.h)
}
