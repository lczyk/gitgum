package commands

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
	"github.com/lczyk/gitgum/internal/ui"
)

// REGRESSION: a failed undo after ctrl-c was treated as a cancel, and never printed.
func TestUndoFailed_IsNotACancel(t *testing.T) {
	t.Parallel()
	err := undoFailed(ui.ErrCancelled, "going back failed too (%v)", errors.New("boom"))
	assert.That(t, !errors.Is(err, ui.ErrCancelled), "reported as a cancel")
	assert.Equal(t, err.Error(), "cancelled; going back failed too (boom)")
	intr := &interrupts{hit: true}
	assert.Equal(t, intr.or(err).Error(), err.Error())
	assert.ContainsString(t, undoFailed(err, "nor the rest").Error(), "boom); nor the rest")
}

func TestPullCommand_InterruptWithAFailedUndoIsReported(t *testing.T) {
	dir, _, _ := pushRepoWithRemoteAhead(t, "remote.txt", "remote change\n")
	shimGitSubcommand(t, "merge", "\"$git\" \"$@\"; kill -INT $PPID; sleep 0.2; exit 130")
	failGitSubcommand(t, "reset")
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: &stubSelector{}, Repo: git.Repo{Dir: dir}}}
	err := cmd.Execute(nil)
	require.Error(t, err, "back failed too")
	assert.That(t, !errors.Is(err, ui.ErrCancelled), "reported as a cancel")
}

// REGRESSION: a commit subject could send escape sequences to the terminal.
func TestSubjectsReachTheTerminalAsText(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "f", "f\n", "feat: \x1b]52;c;ZXZpbA==\a \x1b[2J")
	var out strings.Builder
	io := cmdIO{Out: &out, Err: &out, UI: &stubSelector{}, Repo: git.Repo{Dir: dir}}
	require.NoError(t, (&StatusCommand{cmdIO: io}).Execute([]string{"branch"}))
	require.NoError(t, (&TreeCommand{cmdIO: io}).Execute(nil))
	assert.Equal(t, strings.Count(out.String(), `\x1b]52;c;`), 2, "%q", out.String())
	assert.That(t, !strings.Contains(out.String(), "\x1b]") && !strings.Contains(out.String(), "\x1b[2J"), "%q", out.String())
}

func TestPullCommand_InterruptThatGitDidNotNotice(t *testing.T) {
	dir, _, _ := pushRepoWithRemoteAhead(t, "remote.txt", "remote change\n")
	head := gitLine(t, dir, "rev-parse", "HEAD")
	shimGitSubcommand(t, "merge", "\"$git\" \"$@\"; kill -INT $PPID; sleep 0.2; exit 0")
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: &stubSelector{}, Repo: git.Repo{Dir: dir}}}
	assert.ErrorIs(t, cmd.Execute(nil), ui.ErrCancelled)
	assert.Equal(t, gitLine(t, dir, "rev-parse", "HEAD"), head)
}

// REGRESSION: ctrl-c can stop git after it has stashed the changes, and they were left
// there without a word.
func TestDirtyStash_InterruptedAfterItWasMade(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	temp_repo.WriteFile(t, dir, "README.md", "edited\n")
	shimGitSubcommand(t, "stash", `case "$*" in *"stash push"*) "$git" "$@"; exit 130 ;; esac`)
	_, err := handleDirtyTree(&cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{},
		UI: &stubSelector{selectAnswers: []string{dirtyStashOption("test")}}, Repo: git.Repo{Dir: dir}}, "test")
	assert.Error(t, err, assert.AnyError)
	assert.Equal(t, gitLine(t, dir, "stash", "list"), "")
	assert.Equal(t, readFileIn(t, dir, "README.md"), "edited\n")
}

// If gg can't tell whether git made a stash, the latest one may be an older one.
func TestDirtyStash_LeavesAnOlderStashAlone(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "other.txt", "other\n", "feat: other")
	temp_repo.WriteFile(t, dir, "other.txt", "older\n")
	temp_repo.RunGit(t, dir, "stash")
	older := gitLine(t, dir, "rev-parse", "refs/stash")
	temp_repo.WriteFile(t, dir, "README.md", "edited\n")
	flag := filepath.Join(t.TempDir(), "pushed")
	shimGitSubcommand(t, "refs/stash", `if [ -e "`+flag+`" ]; then exit 130; fi`)
	shimGitSubcommand(t, "stash", `case "$*" in *"stash push"*) touch "`+flag+`"; exit 130 ;; esac`)
	_, err := handleDirtyTree(&cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{},
		UI: &stubSelector{selectAnswers: []string{dirtyStashOption("test")}}, Repo: git.Repo{Dir: dir}}, "test")
	assert.Error(t, err, "git stash list")
	assert.Equal(t, gitLine(t, dir, "stash", "list", "--format=%H"), older)
}

func TestAddRemoteCommand_FailedRollbackIsNotACancel(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	shimGitSubcommand(t, "fetch", "kill -INT $PPID; sleep 0.2; exit 130")
	shimGitSubcommand(t, "remote", `case "$*" in *"remote remove"*) exit 1 ;; esac`)
	cmd := &AddRemoteCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, Repo: git.Repo{Dir: dir}}}
	cmd.Args.Remote = "https://github.com/canonical/widget"
	err := cmd.Execute(nil)
	assert.Error(t, err, "git remote remove canonical")
	assert.That(t, !errors.Is(err, ui.ErrCancelled), "%v", err)
}

func TestPullCommand_UnreadableUndoIsNotACancel(t *testing.T) {
	dir, _, _ := pushRepoWithRemoteAhead(t, "remote.txt", "remote change\n")
	head := gitLine(t, dir, "rev-parse", "HEAD")
	flag := filepath.Join(t.TempDir(), "merged")
	shimGitSubcommand(t, "rev-parse", `if [ -e "`+flag+`" ]; then exit 128; fi`)
	shimGitSubcommand(t, "merge", `"$git" "$@"; touch "`+flag+`"; kill -INT $PPID; sleep 0.2; exit 0`)
	cmd := &PullCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: &stubSelector{}, Repo: git.Repo{Dir: dir}}}
	assert.Error(t, cmd.Execute(nil), "git reset --keep "+head)
}

// REGRESSION: if gg couldn't read what there was to undo, it reported a plain cancel.
func TestUnreadableUndoIsNotACancel(t *testing.T) {
	push := func(dir string) error {
		return (&PushCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{},
			UI: &stubSelector{confirmAnswers: []bool{true}}, Repo: git.Repo{Dir: dir}}}).Execute(nil)
	}
	for name, tt := range map[string]struct {
		cut, read string // the git command that is cut off, and the one that fails from then on
		setup     func(t *testing.T) string
		run       func(dir string) error
		want      string
	}{
		"fast-forward": {"merge", "status", func(t *testing.T) string {
			dir, _, _ := pushRepoWithRemoteAhead(t, "remote.txt", "remote change\n")
			return dir
		}, push, "git reset --hard"},
		"push after a rebase": {"push", "rev-parse", func(t *testing.T) string {
			dir, _, _ := pushRepoWithRemoteAhead(t, "remote.txt", "remote change\n")
			temp_repo.CreateCommit(t, dir, "local.txt", "local\n", "feat: local")
			return dir
		}, push, "git reset --keep"},
		"push to a remote that is gone": {"push", "ls-remote", func(t *testing.T) string {
			dir, _, _ := pushRepoWithRemoteAhead(t, "remote.txt", "remote change\n")
			temp_repo.CreateCommit(t, dir, "local.txt", "local\n", "feat: local")
			return dir
		}, push, "git reset --keep"},
		"new branch": {"fetch", "rev-parse", func(t *testing.T) string {
			dir, _ := temp_repo.NewRepoWithRemote(t)
			temp_repo.RunGit(t, dir, "push", "-q", "origin", "main:feat")
			temp_repo.RunGit(t, dir, "fetch", "-q")
			return dir
		}, func(dir string) error {
			s := &SwitchCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{},
				UI: &stubSelector{confirmAnswers: []bool{true}}, Repo: git.Repo{Dir: dir}}}
			act, err := s.planRemoteSelection("origin", "feat")
			if err != nil {
				return err
			}
			return act()
		}, "'local/feat'"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := tt.setup(t)
			flag := filepath.Join(t.TempDir(), "cut")
			shimGitSubcommand(t, tt.read, `if [ -e "`+flag+`" ]; then exit 128; fi`)
			shimGitSubcommand(t, tt.cut, `touch "`+flag+`"; kill -INT $PPID; sleep 0.2; exit 130`)
			err := tt.run(dir)
			assert.Error(t, err, tt.want)
			assert.That(t, !errors.Is(err, ui.ErrCancelled), "%v", err)
		})
	}
}
