package commands

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/pr"
	"github.com/lczyk/gitgum/internal/ui"
)

// CheckoutPRCommand checks a pull request out as a local branch. Naming one
// ("canonical/42") goes straight to it; with no argument it is the interactive
// dispatcher -- pick a remote, pick a PR. Either way the remote is listed
// first, because a PR number only identifies a PR alongside the remote it
// belongs to: 42 on a fork and 42 upstream are different pull requests.
type CheckoutPRCommand struct {
	cmdIO
	Args struct {
		PR string `positional-arg-name:"[REMOTE/]NUMBER"`
	} `positional-args:"yes"`
}

func (c *CheckoutPRCommand) Execute(args []string) error {
	if err := c.repo().CheckInRepo(); err != nil {
		return err
	}

	var wantRemote string
	var wantNumber int
	if token := strings.TrimSpace(c.Args.PR); token != "" {
		var ok bool
		if wantRemote, wantNumber, ok = pr.ParseToken(token); !ok {
			return fmt.Errorf("%q is not a pull request "+
				"(expected NUMBER, REMOTE/NUMBER, or pr/REMOTE/NUMBER)", token)
		}
	}

	remotes, err := c.repo().GetRemotes()
	if err != nil {
		return fmt.Errorf("getting remotes: %w", err)
	}

	if len(remotes) == 0 {
		return fmt.Errorf("no remotes configured; a pull request is fetched from one")
	}

	var remote string
	switch {
	case wantRemote != "":
		if !slices.Contains(remotes, wantRemote) {
			return fmt.Errorf("no remote named %q (have: %s)", wantRemote, strings.Join(remotes, ", "))
		}
		remote = wantRemote
	case len(remotes) == 1:
		remote = remotes[0] // only one remote: no point asking.
	default:
		remote, err = c.sel().Select("Select a remote to fetch PR from", remotes)
		if err != nil {
			// Only a cancel is "nothing selected"; a picker that actually
			// failed gets its own error rather than a message implying the
			// user backed out.
			if errors.Is(err, ui.ErrCancelled) {
				fmt.Fprintln(c.err(), "No remote selected. Aborting checkout-pr.")
				return err
			}
			return err
		}
	}

	prRefs, err := c.getPRRefs(remote)
	if err != nil {
		return fmt.Errorf("getting PR refs: %w", err)
	}

	if len(prRefs) == 0 {
		return fmt.Errorf("remote %q advertises no pull requests", remote)
	}

	// A named PR still goes through the listing: it is what says whether the PR
	// exists and which of head/merge the remote advertises for it.
	if wantNumber != 0 {
		for _, ref := range prRefs {
			if ref.Number == wantNumber {
				return c.checkoutPR(remote, ref.Number, ref.Type)
			}
		}
		return fmt.Errorf("remote %q has no pull request #%d", remote, wantNumber)
	}

	prOptions := formatPROptions(prRefs)

	selected, err := c.sel().Select("Select a pull request to checkout", prOptions)
	if err != nil {
		if errors.Is(err, ui.ErrCancelled) {
			fmt.Fprintln(c.err(), "No PR selected. Aborting checkout-pr.")
			return err
		}
		return err
	}

	prNumber, prType, err := parsePRSelection(selected)
	if err != nil {
		return err
	}

	return c.checkoutPR(remote, prNumber, prType)
}

func (c *CheckoutPRCommand) getPRRefs(remote string) ([]pr.Ref, error) {
	forge := pr.ForgeOf(c.repo(), remote)
	if err := pr.RefsAdvertised(forge); err != nil {
		return nil, fmt.Errorf("remote %q: %w", remote, err)
	}
	fmt.Fprintln(c.out(), "Fetching pull request references from remote:", remote)
	stdout, err := c.repo().LsRemote(remote)
	if err != nil {
		return nil, fmt.Errorf("listing remote refs: %w", err)
	}

	return pr.ParseRefs(forge, stdout), nil
}

// checkoutPR lands on the PR's branch. It asks all questions and fetches the PR before
// it changes the working tree. If the landing fails or is cancelled, it puts the
// branches back and pops its stash.
func (c *CheckoutPRCommand) checkoutPR(remote string, prNumber int, prType string) error {
	r := c.repo()
	meta := pr.Meta{Remote: remote, Number: prNumber, Type: prType}
	branchName := pr.BranchName(remote, prNumber)

	exists, move := r.BranchExists(branchName), true
	if exists {
		var err error
		if move, err = c.sel().Confirm(
			fmt.Sprintf("'%s' already exists. Reset it to the latest PR state?", localRef(branchName)),
			false,
		); err != nil {
			return err
		}
	}
	intr := catchInterrupts()
	defer intr.stop()
	var tip string
	if move {
		var err error
		fmt.Fprintf(c.out(), "Fetching PR #%d from %s...\n", prNumber, remote)
		if err := r.Fetch(remote, meta.FetchRef(pr.ForgeOf(r, remote))); err != nil {
			return intr.or(fmt.Errorf("fetching PR: %w", err))
		}
		if tip, err = r.GetCommitHash("FETCH_HEAD"); err != nil {
			return intr.or(fmt.Errorf("getting fetched PR commit: %w", err))
		}
	}
	if intr.seen() {
		return ui.ErrCancelled
	}
	// Asked after the fetch, or files made meanwhile would be discarded unlisted.
	// Asked for a plain checkout too, since git refuses to switch if the changes
	// conflict with the other branch.
	applyDirty, err := decideDirtyTree(&c.cmdIO, "checkout-pr")
	if err != nil {
		return intr.or(err)
	}
	back, err := c.wayBack(branchName, exists, tip)
	if err != nil {
		return intr.or(err)
	}
	cleanup, err := applyDirty()
	if err != nil {
		return intr.or(err)
	}
	defer cleanup()
	if intr.seen() {
		return ui.ErrCancelled
	}

	if err := intr.after(c.landOnPR(branchName, tip, exists, meta)); err != nil {
		return back(err)
	}
	switch {
	case !exists:
		fmt.Fprintf(c.out(), "Checked out PR #%d (%s) as '%s'.\n", prNumber, prType, localRef(branchName))
	case move:
		fmt.Fprintf(c.out(), "Reset '%s' to PR #%d (%s).\n", localRef(branchName), prNumber, prType)
	default:
		fmt.Fprintf(c.out(), "Switched to existing '%s'.\n", localRef(branchName))
	}
	return nil
}

// landOnPR creates or checks out branchName, moves it to tip if one is given, and
// records its PR so that a later gg pull can update it.
func (c *CheckoutPRCommand) landOnPR(branchName, tip string, exists bool, meta pr.Meta) error {
	r := c.repo()
	if exists {
		if err := r.Checkout(branchName); err != nil {
			return fmt.Errorf("checking out '%s': %w", localRef(branchName), err)
		}
		if tip != "" {
			// --keep, since --hard would overwrite an untracked file that the PR also has.
			if err := r.ResetKeep(tip); err != nil {
				return fmt.Errorf("resetting branch: %w", err)
			}
		}
	} else if err := r.CheckoutNewBranch(branchName, tip); err != nil {
		return fmt.Errorf("creating and checking out branch: %w", err)
	}
	if err := pr.WriteMeta(r, branchName, meta); err != nil {
		return fmt.Errorf("recording PR metadata: %w", err)
	}
	return nil
}

// wayBack records where HEAD and the PR's branch are, and returns the undo of
// landOnPR. The undo can reset hard, since checkoutPR puts tracked changes away
// before it calls landOnPR.
func (c *CheckoutPRCommand) wayBack(branchName string, exists bool, tip string) (func(cause error) error, error) {
	r := c.repo()
	from, err := r.GetCurrentBranch()
	if err != nil {
		if unborn, _ := r.Unborn(); unborn { // there is no commit to go back to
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
		if exists {
			now, err := r.GetCurrentBranch()
			if err == nil && now == branchName {
				err = r.ResetHard(before)
			}
			if err != nil {
				return undoFailed(cause, "putting '%s' back failed too (%v): it was at %s", localRef(branchName), err, before)
			}
		}
		if err := r.Checkout(from); err != nil {
			return undoFailed(cause, "going back to '%s' failed too (%v)", fromName, err)
		}
		if exists {
			return cause
		}
		now, err := r.BranchTip(branchName)
		if err != nil {
			return undoFailed(cause, "looking for '%s' to delete it again failed too (%v)", localRef(branchName), err)
		}
		// A branch at another commit was made by something else meanwhile.
		if now == tip {
			if _, stderr, err := r.RunWrite("branch", "-D", branchName); err != nil {
				return undoFailed(cause, "deleting '%s' again failed too (%v): %s", localRef(branchName), err, strings.TrimSpace(stderr))
			}
		}
		return cause
	}, nil
}
