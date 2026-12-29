package commands

import (
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
	"github.com/lczyk/gitgum/internal/ui"
)

func TestEmptyCommand_NotInGitRepo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	cmd := &EmptyCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}}
	err := cmd.Execute(nil)

	assert.Error(t, err, assert.AnyError, "should error when not in git repo")
	assert.ContainsString(t, err.Error(), "not inside a git repository")
}

func TestEmptyCommand_NoUpstream(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)

	cmd := &EmptyCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}}
	err := cmd.Execute(nil)

	require.NoError(t, err, "should succeed without upstream")
}

// The push question is asked before the commit exists, so cancelling it has
// nothing to undo -- the old order committed first and then reported failure
// over work that had already succeeded.
func TestEmptyCommand_CancelLeavesHeadAlone(t *testing.T) {
	t.Parallel()
	local, _ := temp_repo.NewRepoWithRemote(t)
	before := strings.TrimSpace(temp_repo.RunGit(t, local, "rev-parse", "HEAD"))

	stub := &stubSelector{confirmErrs: []error{ui.ErrCancelled}}
	cmd := &EmptyCommand{cmdIO: cmdIO{UI: stub, Repo: git.Repo{Dir: local}}}

	assert.ErrorIs(t, cmd.Execute(nil), ui.ErrCancelled, "cancelling stops the command")
	after := strings.TrimSpace(temp_repo.RunGit(t, local, "rev-parse", "HEAD"))
	assert.Equal(t, after, before, "no commit should have been created")
}

// Declining is not cancelling: the commit is the work, so it still happens.
func TestEmptyCommand_DecliningPushStillCommits(t *testing.T) {
	t.Parallel()
	local, _ := temp_repo.NewRepoWithRemote(t)
	before := strings.TrimSpace(temp_repo.RunGit(t, local, "rev-parse", "HEAD"))

	stub := &stubSelector{confirmAnswers: []bool{false}}
	cmd := &EmptyCommand{cmdIO: cmdIO{UI: stub, Out: &strings.Builder{}, Repo: git.Repo{Dir: local}}}

	require.NoError(t, cmd.Execute(nil))
	after := strings.TrimSpace(temp_repo.RunGit(t, local, "rev-parse", "HEAD"))
	assert.That(t, after != before, "the commit should still have been made")
}

// REGRESSION: git can finish the commit despite ctrl-c, and gg then pushed it.
func TestEmptyCommand_InterruptedCommitIsUndone(t *testing.T) {
	for _, exit := range []string{"0", "130"} {
		t.Run("git exits "+exit, func(t *testing.T) {
			dir, remote := temp_repo.NewRepoWithRemote(t)
			head := gitLine(t, dir, "rev-parse", "HEAD")
			shimGitSubcommand(t, "commit", `"$git" "$@"; kill -INT $PPID; sleep 0.2; exit `+exit)
			cmd := &EmptyCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{},
				UI: &stubSelector{confirmAnswers: []bool{true}}, Repo: git.Repo{Dir: dir}}}
			assert.ErrorIs(t, cmd.Execute(nil), ui.ErrCancelled)
			assert.Equal(t, gitLine(t, dir, "rev-parse", "HEAD"), head)
			assert.Equal(t, gitLine(t, remote, "rev-parse", "main"), head)
		})
	}
}

func TestEmptyCommand_LeavesOtherCommitsAlone(t *testing.T) {
	dir, _ := temp_repo.NewRepoWithRemote(t)
	temp_repo.WriteFile(t, dir, "new.txt", "new\n")
	shimGitSubcommand(t, "commit", `"$git" -C `+dir+` add new.txt; "$git" -C `+dir+` commit -q -m "feat: other"; kill -INT $PPID; sleep 0.2; exit 130`)
	cmd := &EmptyCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{},
		UI: &stubSelector{confirmAnswers: []bool{false}}, Repo: git.Repo{Dir: dir}}}
	assert.Error(t, cmd.Execute(nil), "moved meanwhile")
	assert.Equal(t, gitLine(t, dir, "log", "-1", "--format=%s"), "feat: other")
}
