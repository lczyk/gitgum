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

type PullCommand struct {
	cmdIO
	// noNamesakeOffer leaves a branch with no upstream of its own as
	// errNoUpstream rather than offering its remote namesake, for a caller that
	// asked before mutating.
	noNamesakeOffer bool
}

// pullModes lists the integration strategies the picker offers once local and
// upstream have diverged, in display order. A fast-forward is not among them:
// it cannot succeed on a diverged branch, and that is the only case the picker
// is shown for. Rebase leads as the one that keeps history linear without
// discarding anything.
var pullModes = []git.PullMode{git.PullRebase, git.PullMerge, git.PullReset}

// pullLeaveLabel is the picker's way out that is not a cancel: the branch is
// left as it is and the command ends having done nothing, exit 0.
const pullLeaveLabel = "leave as is"

// errNoUpstream is the sentinel pullBranch returns when a non-PR branch has no
// upstream of its own. The `gg pull` command turns it into a user-facing error;
// `gg switch` (which pulls after landing on a branch) treats it as benign -- a
// local-only branch simply has nothing to pull.
var errNoUpstream = errors.New("no upstream configured")

// foreignUpstreamError is errNoUpstream for a branch that does track something,
// only not a remote branch of its own name -- typically <remote>/main, adopted
// by git from the start point the branch was cut off. gg never pulls through
// such an upstream: that would integrate another branch's history.
type foreignUpstreamError struct{ tracks string }

func (e *foreignUpstreamError) Error() string {
	return fmt.Sprintf("tracks '%s', not a branch of its own name", e.tracks)
}

func (e *foreignUpstreamError) Is(target error) bool { return target == errNoUpstream }

// foreignTracks is what a foreignUpstreamError says the branch tracks, "" for
// any other error.
func foreignTracks(err error) string {
	var foreign *foreignUpstreamError
	if errors.As(err, &foreign) {
		return foreign.tracks
	}
	return ""
}

// upstreamConfig is a branch's raw branch.<name>.remote / .merge pair. It is
// read from config rather than resolved through @{u}, so a narrow fetch refspec
// does not hide an upstream.
type upstreamConfig struct{ remote, merge string }

func readUpstreamConfig(r git.Repo, branch string) (upstreamConfig, error) {
	remote, err := r.BranchConfigGet(branch, "remote")
	if err != nil {
		return upstreamConfig{}, err
	}
	merge, err := r.BranchConfigGet(branch, "merge")
	if err != nil {
		return upstreamConfig{}, err
	}
	return upstreamConfig{remote: remote, merge: merge}, nil
}

func (u upstreamConfig) none() bool { return u.remote == "" || u.merge == "" }

// own reports whether the upstream is branch's namesake on a remote -- the only
// upstream gg pulls through.
func (u upstreamConfig) own(branch string) bool {
	return !u.none() && u.remote != "." && u.merge == "refs/heads/"+branch
}

// tracks names the upstream the way gg names branches, "" when there is none.
func (u upstreamConfig) tracks() string {
	if u.none() {
		return ""
	}
	return upstreamShort(u.remote, u.merge)
}

// noUpstream is the error for a branch whose upstream is not its own.
func (u upstreamConfig) noUpstream() error {
	if u.none() {
		return errNoUpstream
	}
	return &foreignUpstreamError{tracks: u.tracks()}
}

func (p *PullCommand) Execute(args []string) error {
	if err := p.repo().CheckInRepo(); err != nil {
		return err
	}

	currentBranch, err := p.repo().GetCurrentBranch()
	if err != nil {
		return fmt.Errorf("getting current branch: %w", err)
	}

	err = p.pullBranch(currentBranch)
	if tracks := foreignTracks(err); tracks != "" {
		return fmt.Errorf("nothing to pull: '%s' %w", localRef(currentBranch), err)
	}
	if errors.Is(err, errNoUpstream) {
		return fmt.Errorf("no upstream configured for '%s'", localRef(currentBranch))
	}
	return err
}

// pullBranch fetches and integrates the currently checked-out branch. It is the
// reusable core behind both `gg pull` and `gg switch`'s post-checkout update.
// The branch must already be checked out (git ops act on the working tree).
// Returns errNoUpstream for a non-PR branch with no upstream of its own, leaving
// the caller to decide whether that's an error.
func (p *PullCommand) pullBranch(currentBranch string) error {
	// A checkout-pr branch has no normal upstream -- it mirrors a PR ref that
	// git can't track. Re-fetch that ref instead of erroring on "no upstream".
	if meta, ok, err := pr.ReadMeta(p.repo(), currentBranch); err != nil {
		return err
	} else if ok {
		return p.pullPR(currentBranch, meta)
	}

	cfg, err := readUpstreamConfig(p.repo(), currentBranch)
	if err != nil {
		return fmt.Errorf("getting upstream: %w", err)
	}
	if !cfg.own(currentBranch) {
		if p.noNamesakeOffer {
			return cfg.noUpstream()
		}
		return p.adoptNamesake(currentBranch, cfg)
	}
	upstream, err := p.repo().GetCurrentBranchUpstream()
	if err != nil {
		return fmt.Errorf("getting upstream: %w", err)
	}
	return p.pullUpstream(currentBranch, upstream)
}

// adoptNamesake handles a branch whose upstream is not its own (cfg) but that
// has a namesake on a remote -- what a push without -u leaves behind, or a
// branch cut off <remote>/main and pushed since. It offers to track that
// namesake and pulls through it on yes. Tracking is its own answer, so a
// declined integration keeps it, but a pull that fails or is cancelled takes it
// back. With no namesake there is nothing to offer: errNoUpstream.
func (p *PullCommand) adoptNamesake(branch string, cfg upstreamConfig) error {
	remote, offered, err := p.askNamesake(branch, cfg)
	if err != nil {
		return err
	}
	if !offered {
		return cfg.noUpstream()
	}
	if remote == "" {
		printLeft(&p.cmdIO, branch, cfg.tracks())
		return nil
	}
	return p.trackAndPull(branch, remote)
}

// askNamesake offers branch's remote namesakes, if it has any, and returns
// the remote picked, "" on a decline. offered is false when there was nothing
// to offer. It only reads and asks; nothing is changed.
func (p *PullCommand) askNamesake(branch string, cfg upstreamConfig) (remote string, offered bool, err error) {
	byRemote, err := p.repo().RemoteBranches()
	if err != nil {
		return "", false, fmt.Errorf("listing remote branches: %w", err)
	}
	remotes := git.NamesakeRemotes(byRemote, branch)
	if len(remotes) == 0 {
		return "", false, nil
	}
	// The namesake on the remote already tracked is the likeliest one meant.
	if i := slices.Index(remotes, cfg.remote); i > 0 {
		remotes = slices.Concat([]string{cfg.remote}, remotes[:i], remotes[i+1:])
	}
	remote, err = p.pickNamesake(branch, remotes, cfg)
	return remote, true, err
}

// trackAndPull points the checked-out branch at remote/branch and pulls
// through it, taking the tracking back if the pull fails or is cancelled.
func (p *PullCommand) trackAndPull(branch, remote string) error {
	intr := catchInterrupts()
	defer intr.stop()
	track := retargetTracking(&p.cmdIO, remote, branch)
	if err := track.do(); err != nil {
		return intr.or(err)
	}
	if err := p.pullUpstream(branch, remote+"/"+branch); err != nil {
		return track.undo(intr.or(err))
	}
	return nil
}

// needsNamesakeOffer reports whether branch would reach the namesake offer on
// a pull -- no PR metadata to pull through and an upstream that is not its
// own -- along with the upstream config the offer is worded from.
func needsNamesakeOffer(r git.Repo, branch string) (bool, upstreamConfig, error) {
	if _, ok, err := pr.ReadMeta(r, branch); err != nil || ok {
		return false, upstreamConfig{}, err
	}
	cfg, err := readUpstreamConfig(r, branch)
	if err != nil {
		return false, upstreamConfig{}, err
	}
	return !cfg.own(branch), cfg, nil
}

// printLeft reports a declined namesake offer: the branch stays as it was --
// untracked, or tracking tracks -- and nothing is pulled.
func printLeft(c *cmdIO, branch, tracks string) {
	if tracks == "" {
		fmt.Fprintf(c.out(), "Left '%s' untracked; nothing pulled.\n", localRef(branch))
		return
	}
	fmt.Fprintf(c.out(), "Left '%s' tracking '%s'; nothing pulled.\n", localRef(branch), tracks)
}

// pullNamesakeLeaveLabel is the namesake picker's decline row for a branch
// with no upstream. One tracking a foreign upstream gets namesakeKeepLabel.
const pullNamesakeLeaveLabel = "leave untracked"

func namesakeKeepLabel(tracks string) string { return fmt.Sprintf("keep '%s'", tracks) }

// pickNamesake asks which remote namesake to track, "" for none. One
// candidate is a yes/no, several are a picker with a way out. The wording
// follows cfg: the branch either has no upstream or tracks a foreign one.
func (p *PullCommand) pickNamesake(branch string, remotes []string, cfg upstreamConfig) (string, error) {
	state, single, several, leave := "has no upstream", "Track it?", "Track", pullNamesakeLeaveLabel
	if tracks := cfg.tracks(); tracks != "" {
		state, single, several, leave = fmt.Sprintf("tracks '%s'", tracks), "Track it instead?", "Track instead", namesakeKeepLabel(tracks)
	}
	if len(remotes) == 1 {
		ok, err := p.sel().Confirm(fmt.Sprintf("'%s' %s, but '%s/%s' exists. %s",
			localRef(branch), state, remotes[0], branch, single), true)
		if err != nil || !ok {
			return "", err
		}
		return remotes[0], nil
	}
	labels := make([]string, 0, len(remotes)+1)
	for _, remote := range remotes {
		labels = append(labels, remote+"/"+branch)
	}
	labels = append(labels, leave)
	choice, err := p.sel().Select(fmt.Sprintf("'%s' %s. %s", localRef(branch), state, several), labels)
	if err != nil || choice == leave {
		return "", err
	}
	for _, remote := range remotes {
		if choice == remote+"/"+branch {
			return remote, nil
		}
	}
	return "", fmt.Errorf("unknown namesake: %s", choice)
}

// pullUpstream fetches upstream and integrates it into the checked-out branch.
func (p *PullCommand) pullUpstream(currentBranch, upstream string) error {
	remote, remoteBranch, ok := strings.Cut(upstream, "/")
	if !ok {
		return fmt.Errorf("unexpected upstream format: %s", upstream)
	}

	// Fetch first (empty refspec -> configured refspecs), so the divergence
	// check below reads the freshly-updated remote-tracking ref rather than a
	// stale cache. On a shallow clone this grabs new tip commits only.
	if err := p.repo().Fetch(remote, ""); err != nil {
		return err
	}
	if err := p.ensureUpstreamRef(remote, remoteBranch, upstream); err != nil {
		return err
	}

	localCommit, err := p.repo().GetCommitHash(git.BranchRev(currentBranch))
	if err != nil {
		return fmt.Errorf("getting local commit: %w", err)
	}
	remoteCommit, err := p.repo().GetCommitHash(upstream)
	if err != nil {
		return fmt.Errorf("getting upstream commit: %w", err)
	}
	if localCommit == remoteCommit {
		fmt.Fprintf(p.out(), "Already up to date. '%s' matches '%s'.\n", localRef(currentBranch), upstream)
		return nil
	}

	// Only a genuine divergence justifies the strategy picker. Work out where
	// local sits relative to upstream:
	//   - strictly behind: ff-only / rebase / merge all collapse to the same
	//     fast-forward, so the picker would offer three labels for one outcome.
	//     Skip it and fast-forward directly.
	//   - strictly ahead: nothing upstream to integrate at all.
	//   - diverged (each side has unique commits): the mode changes the result,
	//     so ask.
	ahead, behind, err := p.repo().AheadBehind(git.BranchRev(currentBranch), upstream)
	if err != nil {
		return fmt.Errorf("checking divergence: %w", err)
	}
	localAhead, upstreamAhead := ahead > 0, behind > 0
	if localAhead && !upstreamAhead {
		fmt.Fprintf(p.out(), "Nothing to pull. '%s' is ahead of '%s'.\n", localRef(currentBranch), upstream)
		return nil
	}

	mode := git.PullFFOnly // strictly behind: every mode fast-forwards.
	if localAhead {        // diverged: let the user pick how to reconcile.
		mode, err = p.selectMode(currentBranch, upstream, ahead, behind)
		if err != nil {
			return err
		}
		if mode == pullLeave {
			fmt.Fprintf(p.out(), "Left '%s' as it is: ahead %d, behind %d of '%s'.\n",
				localRef(currentBranch), ahead, behind, upstream)
			return nil
		}
	}

	// Caught before the stash is made, so a Ctrl-C anywhere from here reaches
	// the undo below as a cancel -- and the deferred pop -- rather than
	// killing gg with the operation half done.
	intr := catchInterrupts()
	defer intr.stop()
	cleanup, err := handleDirtyTree(&p.cmdIO, "pull")
	if err != nil {
		return intr.or(err)
	}
	defer cleanup()

	if err := intr.after(p.repo().Integrate(mode, upstream)); err != nil {
		return p.undoIntegrate(currentBranch, mode, localCommit, err)
	}

	// Render what landed in the same style as `gg diff` (coloured
	// compact-summary) rather than git's plain --stat, which Integrate
	// suppresses. Best-effort: a pull that succeeded is not failed by a
	// diff-render hiccup.
	if newCommit, err := p.repo().GetCommitHash(git.BranchRev(currentBranch)); err == nil && newCommit != localCommit {
		if summary, derr := diffSummary(p.repo(), 0, localCommit+".."+newCommit); derr == nil && summary != "" {
			fmt.Fprintln(p.out(), summary)
		}
	}

	fmt.Fprintf(p.out(), "Pulled '%s' into '%s' (%s).\n", upstream, localRef(currentBranch), mode)
	return nil
}

// ensureUpstreamRef guarantees the remote-tracking ref named by upstream exists
// locally, so the commit lookups and divergence checks that follow have
// something to read.
//
// The fetch above just ran the remote's configured refspecs, so a still-missing
// tracking ref means one of exactly two things. Ask the remote which, rather
// than guessing -- the two want opposite responses:
//
//   - the branch is gone from the remote (or was never pushed): there is nothing
//     to pull and no fetch will conjure it. `gg doctor` already reports this as
//     gone-upstream and prescribes the fix, so just name it here.
//   - the branch is there: then the refspec cannot be covering it -- the
//     signature of a --single-branch clone, which `git clone --depth` implies.
//     Fetch that one ref explicitly, and say how to widen the refspec for good.
//     Leaving their config alone is deliberate; a pull shouldn't rewrite it.
func (p *PullCommand) ensureUpstreamRef(remote, remoteBranch, upstream string) error {
	if p.repo().RefExists(upstream) {
		return nil
	}

	// Reachability, not mere existence: an unreachable remote (auth, DNS) must
	// not be reported as a deleted branch.
	exists, reachable := p.repo().RemoteBranchReachability(remote, remoteBranch)
	if !reachable {
		return fmt.Errorf("no remote-tracking ref for '%s' and remote '%s' could not be queried", upstream, remote)
	}
	if !exists {
		return fmt.Errorf("nothing to pull: upstream '%s' does not exist on remote '%s'", upstream, remote)
	}

	fmt.Fprintf(p.err(),
		"%s remote '%s' has a narrow fetch refspec that does not cover '%s'; fetching it directly.\n"+
			"      widen it permanently with: git config remote.%s.fetch '+refs/heads/*:refs/remotes/%s/*'\n",
		paint(ansiBoldYellow, "note:"), remote, upstream, remote, remote)

	spec := fmt.Sprintf("+refs/heads/%s:refs/remotes/%s", remoteBranch, upstream)
	if err := p.repo().Fetch(remote, spec); err != nil {
		return fmt.Errorf("fetching upstream ref '%s': %w", upstream, err)
	}
	return nil
}

// pullPR updates a checkout-pr branch to the latest PR head. It re-fetches the
// PR ref (which may have been force-pushed) and moves the branch to it:
//   - equal: already up to date.
//   - branch strictly behind: fast-forward (no local commits to lose).
//   - diverged (force-push, or local commits): the fetched head isn't a
//     descendant, so a move means discarding local work -- confirm first
//     (default no), matching `gg checkout-pr`'s reset-to-PR-state behaviour.
func (p *PullCommand) pullPR(branch string, m pr.Meta) error {
	forge := pr.ForgeOf(p.repo(), m.Remote)
	if err := pr.RefsAdvertised(forge); err != nil {
		return fmt.Errorf("remote %q: %w", m.Remote, err)
	}
	if err := p.repo().Fetch(m.Remote, m.FetchRef(forge)); err != nil {
		return err
	}

	local, err := p.repo().GetCommitHash(git.BranchRev(branch))
	if err != nil {
		return fmt.Errorf("getting local commit: %w", err)
	}
	fetched, err := p.repo().GetCommitHash("FETCH_HEAD")
	if err != nil {
		return fmt.Errorf("getting fetched PR commit: %w", err)
	}
	if local == fetched {
		fmt.Fprintf(p.out(), "Already up to date. '%s' matches PR #%d (%s).\n", localRef(branch), m.Number, m.Type)
		return nil
	}

	// Does the branch carry commits the fetched head lacks? If not, the fetched
	// head is a descendant and moving to it is a clean fast-forward.
	localAhead, err := p.repo().IsBranchAheadOfRemote(git.BranchRev(branch), fetched)
	if err != nil {
		return fmt.Errorf("checking divergence: %w", err)
	}
	if localAhead {
		confirmed, err := p.sel().Confirm(
			fmt.Sprintf("'%s' has diverged from PR #%d (force-push or local commits). Reset it to the PR head, discarding local commits?", localRef(branch), m.Number),
			false,
		)
		if err != nil {
			return err
		}
		if !confirmed {
			fmt.Fprintln(p.out(), "Left branch unchanged.")
			return nil
		}
	}

	applyDirty, err := decideDirtyTree(&p.cmdIO, "pull")
	if err != nil {
		return err
	}
	intr := catchInterrupts()
	defer intr.stop()
	cleanup, err := applyDirty()
	if err != nil {
		return intr.or(err)
	}
	defer cleanup()
	if intr.seen() {
		return ui.ErrCancelled
	}

	// --keep, since --hard would overwrite an untracked file that the PR also has.
	if err := intr.after(p.repo().ResetKeep(fetched)); err != nil {
		if uerr := p.repo().ResetHard(local); uerr != nil {
			return undoFailed(err, "putting '%s' back failed too (%v): restore it by hand with git reset --hard %s",
				localRef(branch), uerr, local)
		}
		if errors.Is(err, ui.ErrCancelled) {
			return err
		}
		return fmt.Errorf("resetting to PR head: %w", err)
	}

	if summary, derr := diffSummary(p.repo(), 0, local+".."+fetched); derr == nil && summary != "" {
		fmt.Fprintln(p.out(), summary)
	}
	fmt.Fprintf(p.out(), "Updated '%s' to PR #%d (%s).\n", localRef(branch), m.Number, m.Type)
	return nil
}

// pullLeave is the mode selectMode hands back for the "leave as is" row. It is
// not a git.PullMode Integrate knows, so a caller that forgets to check for it
// gets an "unknown pull mode" error rather than a silent no-op.
const pullLeave git.PullMode = -1

// selectMode prompts for an integration strategy and maps the chosen label
// back to its PullMode. Labels come from PullMode.String(), so the picker and
// the mode stay in sync; the reset row names what it resets to and how much it
// drops, and is confirmed (default no) since it is the one choice that loses
// commits. Declining that confirmation is the same as picking "leave as is".
func (p *PullCommand) selectMode(currentBranch, upstream string, ahead, behind int) (git.PullMode, error) {
	labels := make([]string, 0, len(pullModes)+1)
	byLabel := make(map[string]git.PullMode, len(pullModes)+1)
	for _, m := range pullModes {
		label := m.String()
		if m == git.PullReset {
			label = fmt.Sprintf("reset to '%s' (drop %s)", upstream, localCommits(ahead))
		}
		labels = append(labels, label)
		byLabel[label] = m
	}
	labels = append(labels, pullLeaveLabel)
	byLabel[pullLeaveLabel] = pullLeave

	choice, err := p.sel().Select(
		fmt.Sprintf("Integrate '%s' into '%s' via", upstream, localRef(currentBranch)), labels)
	if err != nil {
		return 0, err
	}
	mode, ok := byLabel[choice]
	if !ok {
		return 0, fmt.Errorf("unknown integration mode: %s", choice)
	}
	if mode == git.PullReset {
		confirmed, err := p.sel().Confirm(
			fmt.Sprintf("Reset '%s' to '%s', dropping %s?", localRef(currentBranch), upstream, localCommits(ahead)), false)
		if err != nil {
			return 0, err
		}
		if !confirmed {
			return pullLeave, nil
		}
	}
	return mode, nil
}

// undoIntegrate puts the branch back after an integration that failed or was
// interrupted part-way, so a pull never leaves a half-done merge or rebase
// behind. What "back" takes depends on how far git got: an operation still in
// progress is aborted, which restores everything itself; otherwise a moved HEAD
// is reset (--keep, the user's changes were stashed before and are not git's to
// discard) and an unmoved one is left alone, as a refused fast-forward leaves
// it. The error that prompted the undo is handed through, annotated when the
// undo itself fails.
func (p *PullCommand) undoIntegrate(currentBranch string, mode git.PullMode, before string, cause error) error {
	if op, yes := p.repo().InProgress(); yes {
		var aerr error
		switch {
		case strings.Contains(op, "rebase"):
			aerr = p.repo().RebaseAbort()
		case strings.Contains(op, "merge"):
			aerr = p.repo().MergeAbort()
		default:
			return undoFailed(cause, "%s is in progress, finish or abort it by hand", op)
		}
		if aerr != nil {
			return undoFailed(cause, "aborting the %s failed too (%v): finish or abort it by hand", mode, aerr)
		}
		fmt.Fprintf(p.err(), "The %s stopped part-way; aborted it, so '%s' is as it was.\n", mode, localRef(currentBranch))
		return cause
	}
	now, err := p.repo().GetCommitHash(git.BranchRev(currentBranch))
	if err == nil && now == before {
		return cause
	}
	if err == nil {
		err = p.repo().ResetKeep(before)
	}
	if err != nil {
		return undoFailed(cause, "putting '%s' back failed too (%v): restore it by hand with git reset --keep %s",
			localRef(currentBranch), err, before)
	}
	fmt.Fprintf(p.err(), "The %s stopped part-way; put '%s' back as it was.\n", mode, localRef(currentBranch))
	return cause
}
