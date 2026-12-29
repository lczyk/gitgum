package commands

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/dirty"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/pr"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
	"github.com/lczyk/gitgum/internal/ui"
)

// End-to-end Execute test: a sole remote is used without prompting, stub
// Selector picks the PR; bare repo has a synthetic refs/pull/1/head pointing at
// HEAD so ls-remote sees one PR.
func TestCheckoutPRCommand_Execute_ChecksOutPR(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)

	bareDir := t.TempDir()
	temp_repo.RunGit(t, bareDir, "init", "--bare")
	temp_repo.RunGit(t, dir, "remote", "add", "origin", bareDir)
	temp_repo.RunGit(t, dir, "push", "origin", "HEAD")

	// Simulate a GitHub-style PR ref on the bare remote.
	headSHA := strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "HEAD"))
	temp_repo.RunGit(t, bareDir, "update-ref", "refs/pull/1/head", headSHA)

	stub := &stubSelector{selectAnswers: []string{"PR #1 (head)"}}
	cmd := &CheckoutPRCommand{cmdIO: cmdIO{UI: stub, Repo: git.Repo{Dir: dir}}}

	err := cmd.Execute(nil)
	require.NoError(t, err)
	assert.Equal(t, currentBranchIn(t, dir), "pr/origin/1")
	// Sole remote skips the picker; only the PR selection prompts.
	assert.Equal(t, len(stub.selectCalls), 1)
	assert.ContainsString(t, stub.selectCalls[0].Prompt, "pull request")

	// PR identity is recorded on the branch so `gg pull` can update it.
	meta, ok, err := pr.ReadMeta(git.Repo{Dir: dir}, "pr/origin/1")
	require.NoError(t, err)
	require.That(t, ok, "PR metadata should be recorded")
	assert.Equal(t, meta.Remote, "origin")
	assert.Equal(t, meta.Number, 1)
	assert.Equal(t, meta.Type, "head")
}

// A launchpad remote is refused before any network call: its merge proposals
// are not refs, so there is nothing to list.
func TestCheckoutPRCommand_Execute_LaunchpadRemoteRefused(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "cloud-init", "https://git.launchpad.net/cloud-init")

	stub := &stubSelector{}
	cmd := &CheckoutPRCommand{cmdIO: cmdIO{UI: stub, Repo: git.Repo{Dir: dir}}}
	cmd.Args.PR = "cloud-init/1"

	err := cmd.Execute(nil)
	require.Error(t, err, "launchpad")
	assert.ContainsString(t, err.Error(), "merge proposals")
	assert.Equal(t, len(stub.selectCalls), 0)
}

// With more than one remote, the picker fires and its answer selects which
// remote to fetch the PR from.
func TestCheckoutPRCommand_Execute_MultipleRemotesPrompts(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)

	bareDir := t.TempDir()
	temp_repo.RunGit(t, bareDir, "init", "--bare")
	temp_repo.RunGit(t, dir, "remote", "add", "upstream", bareDir)
	temp_repo.RunGit(t, dir, "remote", "add", "fork", t.TempDir())
	temp_repo.RunGit(t, dir, "push", "upstream", "HEAD")

	headSHA := strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "HEAD"))
	temp_repo.RunGit(t, bareDir, "update-ref", "refs/pull/1/head", headSHA)

	stub := &stubSelector{selectAnswers: []string{"upstream", "PR #1 (head)"}}
	cmd := &CheckoutPRCommand{cmdIO: cmdIO{UI: stub, Repo: git.Repo{Dir: dir}}}

	err := cmd.Execute(nil)
	require.NoError(t, err)
	assert.Equal(t, currentBranchIn(t, dir), "pr/upstream/1")
	assert.Equal(t, len(stub.selectCalls), 2)
	assert.ContainsString(t, stub.selectCalls[0].Prompt, "remote")
	assert.ContainsString(t, stub.selectCalls[1].Prompt, "pull request")
}

// Naming the PR resolves both prompts away, even with several remotes
// configured -- the token carries the remote as well as the number.
func TestCheckoutPRCommand_Execute_NamedPRSkipsPrompts(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)

	bareDir := t.TempDir()
	temp_repo.RunGit(t, bareDir, "init", "--bare")
	temp_repo.RunGit(t, dir, "remote", "add", "upstream", bareDir)
	temp_repo.RunGit(t, dir, "remote", "add", "fork", t.TempDir())
	temp_repo.RunGit(t, dir, "push", "upstream", "HEAD")

	headSHA := strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "HEAD"))
	temp_repo.RunGit(t, bareDir, "update-ref", "refs/pull/1/head", headSHA)

	stub := &stubSelector{}
	cmd := &CheckoutPRCommand{cmdIO: cmdIO{UI: stub, Repo: git.Repo{Dir: dir}}}
	cmd.Args.PR = "upstream/1"

	require.NoError(t, cmd.Execute(nil))
	assert.Equal(t, currentBranchIn(t, dir), "pr/upstream/1")
	assert.Equal(t, len(stub.selectCalls), 0)
}

// Backing out of a picker stops the command: the contextual line still
// prints, and the cancel propagates so main can exit 130.
func TestCheckoutPRCommand_Execute_CancelStopsTheCommand(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)

	bareDir := t.TempDir()
	temp_repo.RunGit(t, bareDir, "init", "--bare")
	temp_repo.RunGit(t, dir, "remote", "add", "origin", bareDir)
	temp_repo.RunGit(t, dir, "push", "origin", "HEAD")

	headSHA := strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "HEAD"))
	temp_repo.RunGit(t, bareDir, "update-ref", "refs/pull/1/head", headSHA)

	var errBuf strings.Builder
	stub := &stubSelector{selectErrs: []error{ui.ErrCancelled}}
	cmd := &CheckoutPRCommand{cmdIO: cmdIO{UI: stub, Err: &errBuf, Repo: git.Repo{Dir: dir}}}

	assert.ErrorIs(t, cmd.Execute(nil), ui.ErrCancelled, "cancelling stops the command")
	assert.ContainsString(t, errBuf.String(), "No PR selected")
	// still on the branch we started on
	assert.Equal(t, currentBranchIn(t, dir), "main")
}

// A picker that genuinely broke must not be reported as "you didn't select".
func TestCheckoutPRCommand_Execute_PickerFailureIsAnError(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)

	bareDir := t.TempDir()
	temp_repo.RunGit(t, bareDir, "init", "--bare")
	temp_repo.RunGit(t, dir, "remote", "add", "origin", bareDir)
	temp_repo.RunGit(t, dir, "push", "origin", "HEAD")

	headSHA := strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "HEAD"))
	temp_repo.RunGit(t, bareDir, "update-ref", "refs/pull/1/head", headSHA)

	var errBuf strings.Builder
	stub := &stubSelector{selectErrs: []error{errors.New("tty exploded")}}
	cmd := &CheckoutPRCommand{cmdIO: cmdIO{UI: stub, Err: &errBuf, Repo: git.Repo{Dir: dir}}}

	err := cmd.Execute(nil)
	assert.Error(t, err, assert.AnyError, "picker failure")
	assert.ContainsString(t, err.Error(), "tty exploded")
	assert.That(t, !strings.Contains(errBuf.String(), "No PR selected"),
		"a broken picker should not claim the user declined")
}

// A number the remote doesn't advertise is an error, not a silent picker.
func TestCheckoutPRCommand_Execute_UnknownPRNumber(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)

	bareDir := t.TempDir()
	temp_repo.RunGit(t, bareDir, "init", "--bare")
	temp_repo.RunGit(t, dir, "remote", "add", "origin", bareDir)
	temp_repo.RunGit(t, dir, "push", "origin", "HEAD")

	headSHA := strings.TrimSpace(temp_repo.RunGit(t, dir, "rev-parse", "HEAD"))
	temp_repo.RunGit(t, bareDir, "update-ref", "refs/pull/1/head", headSHA)

	cmd := &CheckoutPRCommand{cmdIO: cmdIO{UI: &stubSelector{}, Repo: git.Repo{Dir: dir}}}
	cmd.Args.PR = "99"

	err := cmd.Execute(nil)
	assert.Error(t, err, assert.AnyError, "unknown PR number")
	assert.ContainsString(t, err.Error(), "no pull request #99")
}

func newPRRepo(t *testing.T) (dir, bare string) {
	t.Helper()
	dir, bare = temp_repo.NewRepoWithRemote(t)
	temp_repo.CreateCommit(t, dir, "pr.txt", "pr\n", "feat: pr")
	temp_repo.RunGit(t, dir, "push", "origin", "HEAD:refs/pull/1/head")
	temp_repo.RunGit(t, dir, "reset", "-q", "--hard", "HEAD~1")
	return dir, bare
}

func checkoutPR1(dir string, stub *stubSelector) error {
	cmd := &CheckoutPRCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: dir}}}
	cmd.Args.PR = "1"
	return cmd.Execute(nil)
}

// REGRESSION: the changes were discarded before the fetch, so they were gone even if
// it failed.
func TestCheckoutPRCommand_FailedFetchKeepsTheChanges(t *testing.T) {
	discard := discardLabel(dirty.Plan{Tracked: []string{"README.md"}}, dirty.Options{Tracked: true, Untracked: true})
	for _, exists := range []bool{false, true} {
		dir, _ := newPRRepo(t)
		stub := &stubSelector{selectAnswers: []string{discard}}
		if exists {
			temp_repo.RunGit(t, dir, "branch", "pr/origin/1")
			stub.confirmAnswers = []bool{true}
		}
		temp_repo.WriteFile(t, dir, "README.md", "edited\n")
		t.Run(fmt.Sprintf("branch exists %v", exists), func(t *testing.T) {
			failGitSubcommand(t, "fetch")
			require.Error(t, checkoutPR1(dir, stub), "fetching PR")
			assert.Len(t, stub.selectCalls, 0, "asked before the fetch, when files can still change")
			assert.Equal(t, readFileIn(t, dir, "README.md"), "edited\n")
			assert.Equal(t, currentBranchIn(t, dir), "main")
		})
	}
}

// REGRESSION: a failure after the checkout left the PR's branch checked out.
func TestCheckoutPRCommand_FailureGoesBack(t *testing.T) {
	for _, exists := range []bool{false, true} {
		for name, script := range map[string]string{
			"failed":      "exit 1",
			"interrupted": "kill -INT $PPID; sleep 0.2; exit 130",
			"unnoticed":   `"$git" "$@"; kill -INT $PPID; sleep 0.2; exit 0`,
		} {
			t.Run(fmt.Sprintf("%s, branch exists %v", name, exists), func(t *testing.T) {
				dir, _ := newPRRepo(t)
				stub := &stubSelector{selectAnswers: []string{dirtyStashOption("checkout-pr")}}
				if exists {
					temp_repo.RunGit(t, dir, "branch", "pr/origin/1")
					stub.confirmAnswers = []bool{true}
				}
				temp_repo.WriteFile(t, dir, "README.md", "edited\n")
				refs := gitLine(t, dir, "for-each-ref", "refs/heads")
				shimGitSubcommand(t, "branch.pr/origin/1.gitgum-pr-remote", script)
				err := checkoutPR1(dir, stub)
				assert.Equal(t, errors.Is(err, ui.ErrCancelled), name != "failed")
				require.Error(t, err, assert.AnyError)
				assert.Equal(t, currentBranchIn(t, dir), "main")
				assert.Equal(t, gitLine(t, dir, "for-each-ref", "refs/heads"), refs)
				assert.Equal(t, gitLine(t, dir, "status", "--porcelain"), "M README.md")
				assert.Equal(t, gitLine(t, dir, "stash", "list"), "")
			})
		}
	}
}

// REGRESSION: an untracked file that the PR also has was overwritten without asking.
func TestPRUpdate_KeepsAnUntrackedFile(t *testing.T) {
	t.Parallel()
	for name, update := range map[string]func(dir string) error{
		"checkout-pr": func(dir string) error {
			return checkoutPR1(dir, &stubSelector{confirmAnswers: []bool{true}})
		},
		"pull": func(dir string) error {
			temp_repo.RunGit(t, dir, "checkout", "-q", "pr/origin/1")
			return (&PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: &stubSelector{}, Repo: git.Repo{Dir: dir}}}).Execute(nil)
		},
	} {
		dir, _ := newPRRepo(t)
		temp_repo.RunGit(t, dir, "branch", "pr/origin/1")
		head := gitLine(t, dir, "rev-parse", "pr/origin/1")
		temp_repo.WriteFile(t, dir, "pr.txt", "mine\n")
		assert.Error(t, update(dir), assert.AnyError, name)
		assert.Equal(t, readFileIn(t, dir, "pr.txt"), "mine\n", name)
		assert.Equal(t, gitLine(t, dir, "rev-parse", "pr/origin/1"), head, name)
	}
}

func TestCheckoutPRCommand_KeepsABranchItDidNotMake(t *testing.T) {
	dir, _ := newPRRepo(t)
	shimGitSubcommand(t, "fetch", `"$git" "$@"; "$git" -C `+dir+` branch pr/origin/1; exit 0`)
	require.Error(t, checkoutPR1(dir, &stubSelector{}), "creating and checking out")
	assert.That(t, git.Repo{Dir: dir}.BranchExists("pr/origin/1"), "still there")
	assert.Equal(t, currentBranchIn(t, dir), "main")
}

func TestCheckoutPRCommand_InterruptedStatusIsACancel(t *testing.T) {
	dir, _ := newPRRepo(t)
	shimGitSubcommand(t, "status", "kill -INT $PPID; sleep 0.2; exit 130")
	assert.ErrorIs(t, checkoutPR1(dir, &stubSelector{}), ui.ErrCancelled)
	assert.Equal(t, currentBranchIn(t, dir), "main")
}

// REGRESSION: a failed read of HEAD was taken for a repo with no commit yet, so gg
// went on with no way back.
func TestCheckoutPRCommand_NeedsAWayBack(t *testing.T) {
	dir, _ := newPRRepo(t)
	shimGitSubcommand(t, "rev-parse", `case "$*" in *"-full-name HEAD"|*"-ref HEAD") exit 128 ;; esac`)
	require.Error(t, checkoutPR1(dir, &stubSelector{}), "getting current branch")
	assert.Equal(t, gitLine(t, dir, "symbolic-ref", "HEAD"), "refs/heads/main")
	assert.That(t, !git.Repo{Dir: dir}.BranchExists("pr/origin/1"), "no branch was made")
}

func TestCheckoutPRCommand_UnreadableUndoIsNotACancel(t *testing.T) {
	for _, exists := range []bool{false, true} {
		t.Run(fmt.Sprintf("branch exists %t", exists), func(t *testing.T) {
			dir, _ := newPRRepo(t)
			var answers []bool
			if exists {
				temp_repo.RunGit(t, dir, "branch", "pr/origin/1")
				answers = []bool{true}
			}
			flag := filepath.Join(t.TempDir(), "landed")
			for _, read := range []string{"rev-parse", "for-each-ref"} {
				shimGitSubcommand(t, read, `if [ -e "`+flag+`" ]; then exit 128; fi`)
			}
			shimGitSubcommand(t, "config", `case "$*" in *" config branch."*) touch "`+flag+`"; kill -INT $PPID; sleep 0.2; exit 130 ;; esac`)
			err := checkoutPR1(dir, &stubSelector{confirmAnswers: answers})
			assert.Error(t, err, "failed too")
			assert.That(t, !errors.Is(err, ui.ErrCancelled), "%v", err)
		})
	}
}
