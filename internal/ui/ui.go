package ui

import (
	"context"
	"errors"
	"fmt"

	ff "github.com/lczyk/gitgum/src/fuzzyfinder"
)

// ErrCancelled is returned when the user cancels a selection or confirmation (Ctrl+C or ESC).
var ErrCancelled = errors.New("cancelled")

// ErrInterrupted wraps ErrCancelled for Ctrl+C and Ctrl+D, for prompts where ESC
// only skips a step.
var ErrInterrupted = fmt.Errorf("%w: interrupted", ErrCancelled)

func pickerError(err error) error {
	switch {
	case errors.Is(err, ff.ErrInterrupt):
		return ErrInterrupted
	case errors.Is(err, ff.ErrAbort):
		return ErrCancelled
	}
	return fmt.Errorf("running picker: %w", err)
}

// Select presents options via the fuzzyfinder library and returns the selected item.
func Select(prompt string, options []string, initialQuery ...string) (string, error) {
	return selectWith(ff.Find, 10, prompt, options, initialQuery...)
}

func selectShort(prompt string, options []string, initialQuery ...string) (string, error) {
	return selectWith(ff.Find, 2, prompt, options, initialQuery...)
}

func selectWith(finder func(context.Context, *ff.Feed, ff.Opt) (ff.Result, error), height int, prompt string, options []string, initialQuery ...string) (string, error) {
	if len(options) == 0 {
		return "", fmt.Errorf("no options provided")
	}

	opt := ff.Opt{Prompt: prompt + ": ", Height: height, Reverse: true}
	if len(initialQuery) > 0 {
		opt.Query = initialQuery[0]
	}

	res, err := finder(context.Background(), ff.NewFeedFrom(options), opt)
	if err != nil {
		return "", pickerError(err)
	}
	// Enter with nothing selectable under the query. These pickers offer no
	// other way out, so treat it as the user backing out.
	if len(res.IDs) == 0 {
		return "", ErrCancelled
	}
	return options[res.IDs[0]], nil
}

// SelectStream is like Select but reads candidates from a Feed that may
// change concurrently -- used by callers that stream entries from background
// goroutines (e.g. switch). It returns the picked entry's ID; the caller maps
// that back to whatever the row stands for. ctx is cancelled when the consumer
// is done; that also tells producers to stop. copyText is ff.Opt.CopyText.
func SelectStream(ctx context.Context, prompt string, src *ff.Feed, copyText func(ff.ID) string) (ff.ID, error) {
	opt := ff.Opt{Prompt: prompt + ": ", Height: 10, Reverse: true, CopyText: copyText}
	res, err := ff.Find(ctx, src, opt)
	if err != nil {
		return 0, pickerError(err)
	}
	// Enter with nothing selectable under the query (e.g. every branch is
	// checked out in another worktree). Nothing to hand back, so it reads as
	// a cancellation -- callers already print their own "nothing selected".
	if len(res.IDs) == 0 {
		return 0, ErrCancelled
	}
	return res.IDs[0], nil
}

// Prompt reads a line of free text via the picker. The item list is empty, so
// nothing is ever selectable and Enter can only mean "take what I typed" -- the
// empty-selection case ff.Result documents. What comes back is the query
// verbatim, "" included; validating it is the caller's job.
//
// Returns ErrCancelled on Esc/Ctrl-C.
func Prompt(question string) (string, error) {
	src := ff.NewFeedFrom(nil)
	opt := ff.Opt{Prompt: question + ": ", Height: 1, Reverse: true}
	res, err := ff.Find(context.Background(), src, opt)
	if err != nil {
		return "", pickerError(err)
	}
	return res.Query, nil
}

func confirmWith(selector func(string, []string, ...string) (string, error), prompt string, defaultYes bool) (bool, error) {
	options := []string{"yes", "no"}
	if !defaultYes {
		options = []string{"no", "yes"}
	}
	selected, err := selector(prompt, options)
	if err != nil {
		return false, err
	}
	return selected == "yes", nil
}

// Confirm asks a yes/no question via the fuzzyfinder library.
func Confirm(prompt string, defaultYes bool) (bool, error) {
	return confirmWith(selectShort, prompt, defaultYes)
}

// Selector is the interactive-input surface commands use. Tests inject a stub
// to drive selections deterministically without a TTY; production code uses
// RealSelector (the zero value), which delegates to the package-level functions.
type Selector interface {
	Select(prompt string, options []string, initialQuery ...string) (string, error)
	SelectStream(ctx context.Context, prompt string, src *ff.Feed, copyText func(ff.ID) string) (ff.ID, error)
	MultiSelect(prompt string, options []string) ([]string, error)
	Prompt(question string) (string, error)
	Confirm(prompt string, defaultYes bool) (bool, error)
}

// MultiSelect presents options via the fuzzyfinder library with multi-select
// enabled (Tab to mark, Enter to confirm). Returns the selected items in
// selection order, or ErrCancelled if the user aborts (Esc/Ctrl+C).
func MultiSelect(prompt string, options []string) ([]string, error) {
	if len(options) == 0 {
		return nil, fmt.Errorf("no options provided")
	}
	height := min(10, len(options))
	opt := ff.Opt{Prompt: prompt + ": ", Height: height, Reverse: true, Multi: true}
	res, err := ff.Find(context.Background(), ff.NewFeedFrom(options), opt)
	if err != nil {
		return nil, pickerError(err)
	}
	// Enter with nothing matched marks nothing; same as backing out.
	if len(res.IDs) == 0 {
		return nil, ErrCancelled
	}
	out := make([]string, len(res.IDs))
	for i, id := range res.IDs {
		out[i] = options[id]
	}
	return out, nil
}

// RealSelector is the production Selector. Methods delegate to the
// package-level picker functions.
type RealSelector struct{}

func (RealSelector) Select(prompt string, options []string, initialQuery ...string) (string, error) {
	return Select(prompt, options, initialQuery...)
}

func (RealSelector) SelectStream(ctx context.Context, prompt string, src *ff.Feed, copyText func(ff.ID) string) (ff.ID, error) {
	return SelectStream(ctx, prompt, src, copyText)
}

func (RealSelector) MultiSelect(prompt string, options []string) ([]string, error) {
	return MultiSelect(prompt, options)
}

func (RealSelector) Prompt(question string) (string, error) {
	return Prompt(question)
}

func (RealSelector) Confirm(prompt string, defaultYes bool) (bool, error) {
	return Confirm(prompt, defaultYes)
}
