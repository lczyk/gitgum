package commands

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/src/filetree"
	"github.com/lczyk/gitgum/src/litescreen"
)

// diffModes is the set of modes addressable in auto cascade and in the
// watch tab loop. "untracked" sits before "head" so that local untracked
// files surface in the cascade rather than falling through to the last
// commit's diff -- otherwise a clean tree with only untracked files shows
// HEAD~1..HEAD, which reads as "no local changes" when there are some.
var diffModes = []string{"work", "index", "untracked", "head"}

// diffModeAbout says what each mode shows, in a line for the shell completions.
var diffModeAbout = map[string]string{
	"work":      "Unstaged changes",
	"index":     "Staged changes",
	"untracked": "Untracked files",
	"head":      "The last commit",
}

// untrackedCountTimeout caps per-file line-counting for untracked entries.
// On timeout the entry renders with `+???,-???` and a `+++---` bar marker
// rather than blocking the whole diff render.
const untrackedCountTimeout = 200 * time.Millisecond

type DiffCommand struct {
	cmdIO
	Watch *watchInterval `long:"watch" short:"w" optional:"yes" optional-value:"2" value-name:"INTERVAL" description:"watch mode: redraw every INTERVAL, attached as -w5 or --watch=500ms (default 2s, min 1s)"`
	Args  diffArgs       `positional-args:"yes"`

	// width is the column count the diffstat bars are laid out for. Zero means
	// "measure os.Stdout", which is only right when that is where the output
	// lands: --watch paints onto a litescreen of its own size, so it sets this.
	width int
}

type diffArgs struct {
	Level string `positional-arg-name:"LEVEL" description:"show this level alone: work (unstaged), index (staged), untracked, head (last commit). default: the first of them that has anything"`
}

func (d *DiffCommand) Execute(args []string) error {
	if err := d.repo().CheckInRepo(); err != nil {
		return err
	}
	if len(args) > 0 {
		return fmt.Errorf("diff takes at most one level, got %d more argument(s)", len(args))
	}
	if d.Args.Level != "" && !slices.Contains(diffModes, d.Args.Level) {
		return fmt.Errorf("unknown diff level %q (known: %s)", d.Args.Level, strings.Join(diffModes, ", "))
	}
	if d.Watch != nil {
		return d.runWatch()
	}
	return d.render(d.out())
}

func (d *DiffCommand) render(w io.Writer) error {
	if d.Args.Level == "untracked" {
		return d.renderUntracked(w)
	}
	out, level, err := d.collectOutput()
	if err != nil {
		return err
	}
	if out == "" {
		return nil
	}
	fmt.Fprintln(w, dim("--- "+level+" ---"))
	fmt.Fprintln(w, out)
	return nil
}

func (d *DiffCommand) renderUntracked(w io.Writer) error {
	entries, err := d.collectUntrackedEntries()
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return nil
	}
	fmt.Fprintln(w, dim("--- untracked ---"))
	filetree.Tree(w, entries, filetree.Opts{Dim: dim})
	return nil
}

func (d *DiffCommand) collectUntrackedEntries() ([]filetree.Item, error) {
	// ls-files only looks below the directory it runs in.
	root, err := repoRoot(d.repo())
	if err != nil {
		return nil, err
	}
	out, _, err := git.Repo{Dir: root}.RunRaw("ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	if out == "" {
		return nil, nil
	}
	paths := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	var entries []filetree.Item
	for _, p := range paths {
		if p == "" {
			continue
		}
		full := filepath.Join(root, p)
		ns := countUntrackedLines(full, untrackedCountTimeout)
		entries = append(entries, leafItem("??", p, &ns))
	}
	return entries, nil
}

// countUntrackedLines reads path with a hard deadline. It detects binary
// content via NUL in the first 8 KiB and otherwise counts `\n` plus a
// trailing partial line. On timeout / read error it returns an `unknown`
// numstat -- the renderer surfaces that as `+???,-???` with a `+++---` bar.
func countUntrackedLines(path string, timeout time.Duration) numstat {
	ch := make(chan numstat, 1)
	go func() {
		ch <- doCountUntrackedLines(path)
	}()
	select {
	case n := <-ch:
		return n
	case <-time.After(timeout):
		return numstat{unknown: true}
	}
}

func doCountUntrackedLines(path string) numstat {
	f, err := os.Open(path)
	if err != nil {
		return numstat{unknown: true}
	}
	defer f.Close()
	const sniff = 8 * 1024
	head := make([]byte, sniff)
	n, _ := f.Read(head)
	head = head[:n]
	if bytes.IndexByte(head, 0) >= 0 {
		return numstat{binary: true}
	}
	lines := bytes.Count(head, []byte{'\n'})
	var lastByte byte
	if n > 0 {
		lastByte = head[n-1]
	}
	buf := make([]byte, 32*1024)
	for {
		nn, rerr := f.Read(buf)
		if nn > 0 {
			lines += bytes.Count(buf[:nn], []byte{'\n'})
			lastByte = buf[nn-1]
		}
		if rerr != nil {
			break
		}
	}
	if lastByte != 0 && lastByte != '\n' {
		lines++
	}
	return numstat{added: lines}
}

func (d *DiffCommand) collectDiff(level string) (string, error) {
	switch level {
	case "work":
		out, err := diffSummary(d.repo(), d.width)
		if err != nil {
			return "", fmt.Errorf("git diff: %w", err)
		}
		return out, nil
	case "index":
		out, err := diffSummary(d.repo(), d.width, "--cached")
		if err != nil {
			return "", fmt.Errorf("git diff --cached: %w", err)
		}
		return out, nil
	case "head":
		out, err := diffSummary(d.repo(), d.width, "HEAD~1..HEAD")
		if err != nil {
			return "", nil
		}
		return out, nil
	case "untracked":
		entries, err := d.collectUntrackedEntries()
		if err != nil {
			return "", err
		}
		if len(entries) == 0 {
			return "", nil
		}
		var buf bytes.Buffer
		filetree.Tree(&buf, entries, filetree.Opts{Dim: dim})
		return strings.TrimRight(buf.String(), "\n"), nil
	default:
		return "", fmt.Errorf("unknown diff level: %s", level)
	}
}

// collectOutput runs the cascade (work -> index -> untracked -> head) unless a level was asked for,
// in which case it returns that level directly. returns (output, level, error).
func (d *DiffCommand) collectOutput() (string, string, error) {
	if d.Args.Level != "" {
		out, err := d.collectDiff(d.Args.Level)
		return out, d.Args.Level, err
	}
	for _, level := range diffModes {
		out, err := d.collectDiff(level)
		if err != nil {
			return "", level, err
		}
		if out != "" {
			return out, level, nil
		}
	}
	return "", "", nil
}

var emptyModeMessages = map[string]string{
	"work":      "(no work changes)",
	"index":     "(no index changes)",
	"head":      "(no commits)",
	"untracked": "(no untracked)",
}

func (d *DiffCommand) runWatch() error {
	if !stdoutIsTTY() {
		return errors.New("--watch requires a tty")
	}
	interval := *d.Watch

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

	// primary: the mode tab cycles from. shown with <> braces.
	// pinned: modes that stay visible across tab switches. shown bold.
	// 1..N: set primary, clear all pins.
	// tab: advance primary to next, clear all pins.
	// shift+tab: pin current primary, advance primary to next.
	// !/@/#/$: toggle pin on mode 1/2/3/4.
	primaryMode := d.Args.Level
	if primaryMode == "" {
		for _, level := range diffModes {
			out, err := d.collectDiff(level)
			if err == nil && out != "" {
				primaryMode = level
				break
			}
		}
		if primaryMode == "" {
			primaryMode = "work"
		}
	}
	pinned := map[string]bool{}

	nextMode := func(from string) string {
		for i, m := range diffModes {
			if m == from {
				return diffModes[(i+1)%len(diffModes)]
			}
		}
		return diffModes[0]
	}

	isActive := func(m string) bool {
		return m == primaryMode || pinned[m]
	}

	activeCount := func() int {
		n := 1
		for _, m := range diffModes {
			if m != primaryMode && pinned[m] {
				n++
			}
		}
		return n
	}

	var (
		cachedLines  []string
		cachedErr    error
		scrollOffset = 0
		tailMode     = true
	)

	refreshCache := func() {
		cachedErr = nil
		cachedLines = nil
		d.width, _ = scr.Size()
		multi := activeCount() > 1

		// The active modes are unrelated diffs, so a tick costs the slowest
		// rather than their sum. Results stay keyed by mode, since the tabs
		// render in diffModes order however they finish.
		var active []string
		for _, m := range diffModes {
			if isActive(m) {
				active = append(active, m)
			}
		}
		collected := make([]string, len(active))
		errs := make([]error, len(active))
		var wg sync.WaitGroup
		wg.Add(len(active))
		for i, m := range active {
			go func() {
				defer wg.Done()
				collected[i], errs[i] = d.collectDiff(m)
			}()
		}
		wg.Wait()

		first := true
		for i, m := range active {
			out, cErr := collected[i], errs[i]
			if cErr != nil {
				cachedErr = cErr
				cachedLines = nil
				return
			}
			if !first && multi {
				cachedLines = append(cachedLines, "")
			}
			if multi {
				cachedLines = append(cachedLines, ansiDim+"--- "+m+" ---"+ansiReset)
			}
			first = false
			body := strings.Trim(out, "\n")
			if body == "" {
				cachedLines = append(cachedLines, emptyModeMessages[m])
			} else {
				cachedLines = append(cachedLines, strings.Split(body, "\n")...)
			}
		}
	}

	frame := newWatchFrame(scr)
	redraw := func() {
		frame.Begin()
		frame.Header(interval, "", "j/k g/G tab q")
		w, h := scr.Size()
		dimStyle := tcell.StyleDefault.Dim(true)
		boldDimStyle := tcell.StyleDefault.Bold(true).Dim(true)
		frame.ExtraRow(func(y int) {
			x := 0
			for i, m := range diffModes {
				if i > 0 {
					writePlain(scr, x, y, " ", dimStyle, w, h)
					x++
				}
				n := i + 1
				var label string
				var style tcell.Style
				switch {
				case m == primaryMode:
					label = fmt.Sprintf("<%d:%s>", n, m)
					style = boldDimStyle
				case pinned[m]:
					label = fmt.Sprintf("%d:%s", n, m)
					style = boldDimStyle
				default:
					label = fmt.Sprintf("%d:%s", n, m)
					style = dimStyle
				}
				writePlain(scr, x, y, label, style, w, h)
				x += len(label)
			}
		})
		frame.Body(cachedLines, &scrollOffset, &tailMode, cachedErr)
		frame.End()
	}

	// number keys 1..N select the Nth tab as primary; their shifted symbols
	// toggle a pin on that tab. both derive from diffModes so the bindings
	// stay in lockstep with the rendered tab strip.
	shiftSymbols := []rune{'!', '@', '#', '$', '%'}
	shiftedNum := map[rune]string{}
	for i, m := range diffModes {
		if i < len(shiftSymbols) {
			shiftedNum[shiftSymbols[i]] = m
		}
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
				switch {
				case ev.Rune() >= '1' && ev.Rune() <= '9' && int(ev.Rune()-'1') < len(diffModes):
					primaryMode = diffModes[ev.Rune()-'1']
					clear(pinned)
					refreshCache()
				case ev.Key() == tcell.KeyTab:
					clear(pinned)
					primaryMode = nextMode(primaryMode)
					refreshCache()
				case ev.Key() == tcell.KeyBacktab:
					pinned[primaryMode] = true
					primaryMode = nextMode(primaryMode)
					refreshCache()
				case shiftedNum[ev.Rune()] != "":
					// TODO: primary-fallover UX when shift+number deselects
					// the active primary feels clunky. revisit.
					m := shiftedNum[ev.Rune()]
					if m == primaryMode && activeCount() > 1 {
						delete(pinned, m)
						for _, candidate := range diffModes {
							if pinned[candidate] {
								primaryMode = candidate
								delete(pinned, candidate)
								break
							}
						}
					} else if pinned[m] {
						delete(pinned, m)
					} else {
						pinned[m] = true
					}
					refreshCache()
				default:
					if !handleWatchKey(ev, &scrollOffset, &tailMode, h) {
						return nil
					}
				}
				redraw()
			}
		}
	}
}
