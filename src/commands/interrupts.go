package commands

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/ui"
)

// interrupts catches Ctrl-C while a command is changing things, so gg lives to
// undo what it has done -- and to run its deferred cleanups, the auto-stash pop
// above all -- instead of dying part-way; git, sent the same signal, still
// stops. Every command takes one before its first write and holds it until the
// last; a prompt never sees the signal, since the picker owns the terminal in
// raw mode and reports Ctrl-C as a cancel itself.
type interrupts struct {
	ch  chan os.Signal
	hit bool
}

func catchInterrupts() *interrupts {
	i := &interrupts{ch: make(chan os.Signal, 1)}
	signal.Notify(i.ch, os.Interrupt)
	return i
}

func (i *interrupts) stop() { signal.Stop(i.ch) }

// seen reports whether a Ctrl-C has arrived since catching began.
func (i *interrupts) seen() bool {
	if !i.hit {
		select {
		case <-i.ch:
			i.hit = true
		default:
		}
	}
	return i.hit
}

// after is like or, but also returns a cancel if a Ctrl-C arrived and the step still
// succeeded, since git can finish without noticing it. It is for a last step that can
// be undone.
func (i *interrupts) after(err error) error {
	if err == nil && i.seen() {
		return ui.ErrCancelled
	}
	return i.or(err)
}

// or turns a failure into a cancel if a Ctrl-C has arrived, unless err is a failed
// undo. The signal can trail the failure it caused by a moment, so it is given one.
func (i *interrupts) or(err error) error {
	var undo *undoError
	if err == nil || errors.As(err, &undo) {
		return err
	}
	if !i.hit {
		select {
		case <-i.ch:
			i.hit = true
		case <-time.After(100 * time.Millisecond):
		}
	}
	if i.hit {
		return ui.ErrCancelled
	}
	return err
}

// wayBack records where HEAD and branchName are, and returns the undo of checking
// branchName out. The undo deletes a new branch if it is still at tip. It resets an
// existing one with --hard, so the user's changes must be put away before the checkout.
func (c *cmdIO) wayBack(branchName string, exists bool, tip string) (func(cause error) error, error) {
	r := c.repo()
	from, err := r.GetCurrentBranch()
	if err != nil {
		if unborn, _ := r.Unborn(); unborn {
			return func(cause error) error { return cause }, nil
		}
		return nil, fmt.Errorf("getting current branch: %w", err)
	}
	fromName := localRef(from)
	if from == "HEAD" {
		if from, err = r.GetCommitHash("HEAD"); err != nil {
			return nil, fmt.Errorf("getting current commit: %w", err)
		}
		fromName = from
	}
	var before string
	if exists {
		if before, err = r.GetCommitHash(git.BranchRev(branchName)); err != nil {
			return nil, fmt.Errorf("getting local commit: %w", err)
		}
	}
	return func(cause error) error {
		now, err := r.GetCurrentBranch()
		if err != nil {
			return undoFailed(cause, "going back to '%s' failed too (%v)", fromName, err)
		}
		if now == branchName {
			if exists {
				if err := r.ResetHard(before); err != nil {
					return undoFailed(cause, "putting '%s' back failed too (%v): it was at %s", localRef(branchName), err, before)
				}
			}
			if err := r.Checkout(from); err != nil {
				return undoFailed(cause, "going back to '%s' failed too (%v)", fromName, err)
			}
		}
		if exists {
			return cause
		}
		made, err := r.BranchTip(branchName)
		if err != nil {
			return undoFailed(cause, "looking for '%s' to delete it again failed too (%v)", localRef(branchName), err)
		}
		// If it is at another commit, something else made or updated it.
		if made == tip {
			if _, stderr, err := r.RunWrite("branch", "-D", branchName); err != nil {
				return undoFailed(cause, "deleting '%s' again failed too (%v): %s", localRef(branchName), err, strings.TrimSpace(stderr))
			}
		}
		return cause
	}, nil
}

type undoError struct{ msg string }

func (e *undoError) Error() string { return e.msg }

// undoFailed adds a failed undo to the error that prompted it. The result never
// counts as a cancel, since a cancel is reported without a message.
func undoFailed(cause error, format string, args ...any) error {
	return &undoError{msg: cause.Error() + "; " + fmt.Sprintf(format, args...)}
}
