package fuzzyfinder

// Opt configures a fuzzy-finder run. The zero value is valid; only set the
// fields you want to override.
type Opt struct {
	// Prompt is the string drawn before the query. Defaults to "> ".
	Prompt string
	// Header is a static line displayed above the items.
	Header string
	// Query pre-fills the picker's query.
	Query string
	// SelectOne auto-selects the only matching item without showing the UI.
	// The decision waits for the feed to be closed (Feed.Close), so the
	// stream is known to be complete.
	SelectOne bool
	// Reverse renders the prompt at the top with items growing downward.
	// Default is bottom-up (prompt at bottom).
	Reverse bool
	// Multi lets the user select multiple items via Tab. When false, the
	// result carries at most one element.
	Multi bool
	// Mouse turns the mouse on: the wheel moves the cursor, a click moves the
	// cursor to an item, and clicking the cursor's item is like Enter. With Multi, a
	// right click moves the cursor to an item and toggles it. Off by default,
	// since selecting text then needs shift held and the wheel no longer
	// scrolls the terminal's history. A Screen without an EnableMouse method
	// must turn on mouse reports by itself.
	Mouse bool
	// CopyText returns what Ctrl-Y puts on the clipboard for an item, or "" for
	// nothing. Nil copies the whole item, without its styles when Ansi is set.
	// It is called with the picker's lock held, so it must be quick. Ctrl-Y does
	// nothing on a Screen without a SetClipboard method.
	CopyText func(ID) string
	// Height controls inline rendering. Counts item rows only -- the prompt
	// and number-line (and header, when set) are drawn in addition.
	//   0   fullscreen (alt-screen)
	//   N>0 N visible item rows; prompt+number-line+header drawn above/below
	//   N<0 terminal_rows + N (raw band size)
	// Honored only by the default litescreen renderer; a Screen injected
	// via Opt.Screen interprets size itself.
	Height int
	// RedrawAggressive periodically forces a full repaint instead of the
	// O(diff) emit, so stray bytes in cells the picker believes unchanged get
	// painted over. Set this when a sibling process may write to the same
	// terminal as the picker (e.g. `find ~ | fuzzyfinder`, where find's
	// stderr "permission denied" lines tear the picker). Repaints run on
	// their own slow cadence (repaintInterval), not on every frame: a few KB
	// of ANSI at the redraw rate is enough output to make the cursor visibly
	// blink. Tearing therefore survives up to one interval, and repaints keep
	// running for as long as the picker is open -- a feed that has stopped
	// changing is no evidence the producer has stopped writing to the
	// terminal. Safe to leave off otherwise.
	RedrawAggressive bool
	// Ansi treats item strings as carrying ANSI SGR escape sequences.
	// Items are parsed once, drawn with their native style, and stripped
	// for matching. The cursor and search-highlight overrides still apply
	// (and win) over the per-rune ansi style. When false (default), items
	// are drawn as plain text and any escapes render as literal cells.
	Ansi bool
	// Negate enables fzf-style negative needles: a query term prefixed with
	// '!' (e.g. "!foo") matches items that do NOT contain the rest of the
	// term. A bare "!" is ignored. When false (default), '!' is treated as a
	// literal character in the needle.
	Negate bool
	// Screen injects a custom rendering backend. Nil (default) makes the
	// picker create its own litescreen backend sized by Height. When set,
	// the screen must be uninitialised; the picker takes ownership for the
	// duration of the run -- it calls Init, wires event delivery, and Finis
	// the screen on exit.
	Screen Screen
}

func (o Opt) withDefaults() Opt {
	if o.Prompt == "" {
		o.Prompt = "> "
	}
	return o
}
