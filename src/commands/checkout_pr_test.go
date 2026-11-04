package commands

import (
	"errors"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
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
