package commands

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/dirty"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
	"github.com/lczyk/gitgum/internal/ui"
)

// Same as switch: escaping the branch picker after choosing discard must leave
// the working tree untouched.
func TestBranchCommand_Execute_DiscardWaitsForSelection(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.WriteFile(t, dir, "README.md", "edited\n")

	var buf strings.Builder
	stub := &stubSelector{
		selectAnswers: []string{discardLabel(
			dirty.Plan{Tracked: []string{"README.md"}},
			dirty.Options{Tracked: true, Untracked: true})},
		selectErrs: []error{nil, ui.ErrCancelled},
	}
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &buf, Err: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: dir}}}

	err := cmd.Execute(nil)
	assert.ErrorIs(t, err, ui.ErrCancelled)
	assert.Equal(t, strings.TrimSpace(temp_repo.RunGit(t, dir, "status", "--porcelain")), "M README.md")
	assert.That(t, !strings.Contains(buf.String(), "Discarded"), "nothing was discarded")
}

func TestBranchCommand_NotInGitRepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	cmd := &BranchCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}}
	err := cmd.Execute(nil)

	assert.Error(t, err, assert.AnyError, "should error when not in git repo")
	assert.ContainsString(t, err.Error(), "not inside a git repository")
}

func TestBranchCommand_CreatesOffPickedLocalBranch(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "branch", "feature")

	var buf strings.Builder
	stub := &stubSelector{
		selectAnswers: []string{"local: feature"},
		promptAnswers: []string{"feat/new"},
	}
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: dir}}}

	require.NoError(t, cmd.Execute(nil))
	assert.Equal(t, currentBranchIn(t, dir), "feat/new")
	assert.ContainsString(t, buf.String(), "Created and switched to 'local/feat/new' off 'feature'.")

	// The new branch starts where the picked one did, not where HEAD was.
	head := strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "feat/new"))
	feature := strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "feature"))
	assert.Equal(t, head, feature)
}

// Cutting a branch off a detached HEAD is how commits made there stop being
// unreachable, so `branch` offers HEAD as a start point -- unlike `switch`,
// which can only refuse to check it out.
func TestBranchCommand_CreatesOffDetachedHEAD(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "a", "chore: second")
	temp_repo.RunGit(t, dir, "checkout", "--detach", "HEAD~1")
	temp_repo.CreateCommit(t, dir, "b.txt", "b", "feat: work done while detached")
	detached := strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "HEAD"))
	short := detachedShortSHA(git.Repo{Dir: dir}, "")

	var buf strings.Builder
	stub := &stubSelector{
		selectAnswers: []string{"local: HEAD (detached at " + short + ")"},
		promptAnswers: []string{"feat/rescued"},
	}
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: dir}}}

	require.NoError(t, cmd.Execute(nil))
	assert.Equal(t, currentBranchIn(t, dir), "feat/rescued")
	assert.ContainsString(t, buf.String(), "Created and switched to 'local/feat/rescued' off '"+short+"'.")

	// the branch carries the once-orphaned commit
	assert.Equal(t, strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "feat/rescued")), detached)
}

// The current branch is a valid start point -- and the most common one -- so it
// must be offered rather than filtered out the way switch does.
func TestBranchCommand_CreatesOffCurrentBranch(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	current := currentBranchIn(t, dir)

	var buf strings.Builder
	stub := &stubSelector{
		selectAnswers: []string{"local: " + current + currentBranchMarker},
		promptAnswers: []string{"wip"},
	}
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: dir}}}

	require.NoError(t, cmd.Execute(nil))
	assert.Equal(t, currentBranchIn(t, dir), "wip")
}

func TestBranchCommand_PromptsForName(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "branch", "feature")

	stub := &stubSelector{
		selectAnswers: []string{"local: feature"},
		promptAnswers: []string{"other"},
	}
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: dir}}}

	require.NoError(t, cmd.Execute(nil))
	require.Equal(t, len(stub.promptCalls), 1)
	assert.Equal(t, stub.promptCalls[0].Prompt, "New branch name")
}

func TestBranchCommand_RejectsExistingName(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "branch", "feature")
	current := currentBranchIn(t, dir)

	stub := &stubSelector{
		selectAnswers: []string{"local: " + current + currentBranchMarker},
		promptAnswers: []string{"feature"},
	}
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: dir}}}

	err := cmd.Execute(nil)
	assert.Error(t, err, assert.AnyError, "should refuse to clobber an existing branch")
	assert.ContainsString(t, err.Error(), "already exists")
	assert.Equal(t, currentBranchIn(t, dir), current)
}

// The prompt returns the query verbatim, so a bare Enter (and its whitespace
// cousin) reaches promptName and has to be rejected there.
func TestBranchCommand_RejectsEmptyName(t *testing.T) {
	t.Parallel()

	for name, answer := range map[string]string{"bare enter": "", "whitespace": "   "} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := temp_repo.NewRepo(t)
			current := currentBranchIn(t, dir)

			stub := &stubSelector{
				selectAnswers: []string{"local: " + current + currentBranchMarker},
				promptAnswers: []string{answer},
			}
			cmd := &BranchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: dir}}}

			err := cmd.Execute(nil)
			assert.Error(t, err, assert.AnyError, "should refuse an empty name")
			assert.ContainsString(t, err.Error(), "empty branch name")
			assert.Equal(t, currentBranchIn(t, dir), current)
		})
	}
}

// Branching off a remote-tracking ref must not inherit it as upstream: the new
// branch is ours, and a later `gg push` would otherwise target someone else's.
func TestBranchCommand_RemoteStartPointDoesNotTrack(t *testing.T) {
	t.Parallel()
	local, _ := temp_repo.NewRepoWithRemote(t)
	temp_repo.RunGit(t, local, "fetch", "origin")

	var buf strings.Builder
	stub := &stubSelector{
		selectAnswers: []string{"local/remote: origin/main" + currentBranchMarker},
		promptAnswers: []string{"feat/off-remote"},
	}
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: local}}}

	require.NoError(t, cmd.Execute(nil))
	assert.Equal(t, currentBranchIn(t, local), "feat/off-remote")

	upstream, err := git.Repo{Dir: local}.GetBranchTrackingRemote("feat/off-remote")
	require.NoError(t, err)
	assert.Equal(t, upstream, "")
}

// A remote start point is fetched first, same as switch does -- branching off a
// ref that silently lagged the remote by however long since the last fetch is
// the surprising behaviour.
func TestBranchCommand_RemoteStartPointIsFetchedFirst(t *testing.T) {
	t.Parallel()
	local, remote := temp_repo.NewRepoWithRemote(t)
	temp_repo.RunGit(t, local, "fetch", "origin")

	// Advance origin/main behind local's back, via a second clone.
	other := t.TempDir()
	temp_repo.RunGit(t, other, "clone", remote, ".")
	temp_repo.RunGit(t, other, "config", "user.name", "Test User")
	temp_repo.RunGit(t, other, "config", "user.email", "test@example.com")
	temp_repo.RunGit(t, other, "config", "commit.gpgsign", "false")
	// Escape the user's global hooks (a pre-push hook blocks agent pushes).
	temp_repo.RunGit(t, other, "config", "core.hooksPath", ".git/hooks")
	temp_repo.CreateCommit(t, other, "new.txt", "new", "feat: land upstream")
	temp_repo.RunGit(t, other, "push", "origin", "main")
	// a tag of that name must not be fetched in its place
	temp_repo.RunGit(t, other, "push", "origin", "HEAD~1:refs/tags/main")
	upstreamTip := strings.TrimSpace(temp_repo.RunGit(t, other, "rev-parse", "HEAD"))

	var buf strings.Builder
	stub := &stubSelector{
		selectAnswers: []string{"local/remote: origin/main" + currentBranchMarker},
		promptAnswers: []string{"feat/fresh"},
	}
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &buf, Err: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: local}}}

	require.NoError(t, cmd.Execute(nil))
	assert.ContainsString(t, buf.String(), "Fetching 'origin/main'...")

	// Without the fetch the new branch would sit on the pre-push tip.
	got := strings.TrimSpace(temp_repo.RunGit(t, local, "rev-parse", "feat/fresh"))
	assert.Equal(t, got, upstreamTip)
}

// A branch checked out in another worktree can't be switched to or deleted, but
// it's a perfectly good start point -- so the picker must leave it selectable
// and unmarked, and applying the selection must not choke on a display suffix.
func TestBranchCommand_CheckedOutElsewhereIsAValidStartPoint(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "branch", "feature")
	temp_repo.RunGit(t, dir, "worktree", "add", t.TempDir(), "feature")

	var buf strings.Builder
	stub := &stubSelector{
		selectAnswers: []string{"local: feature"},
		promptAnswers: []string{"feat/child"},
	}
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &buf, UI: stub, Repo: git.Repo{Dir: dir}}}

	require.NoError(t, cmd.Execute(nil))
	assert.Equal(t, currentBranchIn(t, dir), "feat/child")
}

func TestStartPointFor(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		pick branchPick
		want startPoint
	}{
		"local":            {pick: branchPick{kind: localBranch, branch: "feature"}, want: startPoint{ref: "feature"}},
		"local with slash": {pick: branchPick{kind: localBranch, branch: "feat/login"}, want: startPoint{ref: "feat/login"}},
		"detached head":    {pick: branchPick{kind: detachedHead, branch: "cf10b5f"}, want: startPoint{ref: "cf10b5f"}},
		"current local":    {pick: branchPick{kind: localBranch, branch: "main", current: true}, want: startPoint{ref: "main"}},
		// a tracked local branch cuts from its remote-tracking ref, not the
		// possibly-stale local one -- same as a bare remote row.
		"current tracked": {pick: branchPick{kind: trackedBranch, remote: "origin", branch: "main", current: true}, want: startPoint{
			ref: "origin/main", remote: "origin", branch: "main",
		}},
		"tracked": {pick: branchPick{kind: trackedBranch, remote: "origin", branch: "feat/login"}, want: startPoint{
			ref: "origin/feat/login", remote: "origin", branch: "feat/login",
		}},
		"remote": {pick: branchPick{kind: remoteBranch, remote: "origin", branch: "feat/login"}, want: startPoint{
			ref: "origin/feat/login", remote: "origin", branch: "feat/login",
		}},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, startPointFor(c.pick), c.want)
		})
	}
}

// REGRESSION: git refused the name only after the changes were discarded.
func TestBranchCommand_RefusedNameKeepsTheChanges(t *testing.T) {
	t.Parallel()
	discard := discardLabel(dirty.Plan{Tracked: []string{"README.md"}}, dirty.Options{Tracked: true, Untracked: true})
	for _, name := range []string{"a..b", "main/below", "-m", "-D"} {
		dir := temp_repo.NewRepo(t)
		temp_repo.WriteFile(t, dir, "README.md", "edited\n")
		cmd := &BranchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: &stubSelector{
			selectAnswers: []string{discard, "local: main" + currentBranchMarker}, promptAnswers: []string{name}}, Repo: git.Repo{Dir: dir}}}
		assert.Error(t, cmd.Execute(nil), "creating 'local/"+name+"'")
		assert.Equal(t, readFileIn(t, dir, "README.md"), "edited\n", name)
		assert.Equal(t, gitLine(t, dir, "branch", "--list"), "* main", name)
	}
}

func TestBranchCommand_FailureGoesBack(t *testing.T) {
	for name, exit := range map[string]string{
		"failed":      "exit 1",
		"interrupted": "kill -INT $PPID; sleep 0.2; exit 130",
		"unnoticed":   "kill -INT $PPID; sleep 0.2; exit 0",
	} {
		t.Run(name, func(t *testing.T) {
			dir := temp_repo.NewRepo(t)
			temp_repo.WriteFile(t, dir, "README.md", "edited\n")
			flag := filepath.Join(t.TempDir(), "done")
			shimGitSubcommand(t, "checkout", `if [ ! -e "`+flag+`" ]; then touch "`+flag+`"; "$git" "$@"; `+exit+`; fi`)
			cmd := &BranchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: &stubSelector{
				selectAnswers: []string{dirtyStashOption("branch"), "local: main" + currentBranchMarker}, promptAnswers: []string{"feat"}}, Repo: git.Repo{Dir: dir}}}
			err := cmd.Execute(nil)
			assert.Error(t, err, assert.AnyError)
			assert.Equal(t, errors.Is(err, ui.ErrCancelled), name != "failed", "%v", err)
			assert.Equal(t, currentBranchIn(t, dir), "main")
			assert.That(t, !git.Repo{Dir: dir}.BranchExists("feat"), "the new branch is gone again")
			assert.Equal(t, readFileIn(t, dir, "README.md"), "edited\n")
		})
	}
}

func TestBranchCommand_InterruptedCreateKeepsTheChanges(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	temp_repo.WriteFile(t, dir, "README.md", "edited\n")
	discard := discardLabel(dirty.Plan{Tracked: []string{"README.md"}}, dirty.Options{Tracked: true, Untracked: true})
	shimGitSubcommand(t, "refs/heads/main", `case "$*" in *" feat refs/heads/main") "$git" "$@"; kill -INT $PPID; sleep 0.2; exit 0 ;; esac`)
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: &stubSelector{
		selectAnswers: []string{discard, "local: main" + currentBranchMarker}, promptAnswers: []string{"feat"}}, Repo: git.Repo{Dir: dir}}}
	assert.ErrorIs(t, cmd.Execute(nil), ui.ErrCancelled)
	assert.Equal(t, readFileIn(t, dir, "README.md"), "edited\n")
	assert.That(t, !git.Repo{Dir: dir}.BranchExists("feat"), "the new branch is gone again")
}

// git refuses to stash while there are conflicts.
func TestBranchCommand_ConflictsLeaveNoBranch(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "checkout", "-q", "-b", "other")
	temp_repo.CreateCommit(t, dir, "README.md", "theirs\n", "feat: theirs")
	temp_repo.RunGit(t, dir, "checkout", "-q", "main")
	temp_repo.CreateCommit(t, dir, "README.md", "ours\n", "feat: ours")
	_, err := temp_repo.RunGitAllowFail(t, dir, "merge", "other")
	require.Error(t, err, assert.AnyError)
	cmd := &BranchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: &stubSelector{
		selectAnswers: []string{dirtyStashOption("branch"), "local: main" + currentBranchMarker}, promptAnswers: []string{"feat"}}, Repo: git.Repo{Dir: dir}}}
	assert.Error(t, cmd.Execute(nil), "git stash push")
	assert.That(t, !git.Repo{Dir: dir}.BranchExists("feat"), "the new branch is gone again")
}
