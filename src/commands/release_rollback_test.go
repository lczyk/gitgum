package commands

import (
	"errors"
	"os"
	"os/exec"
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

func newReleasableRepo(t *testing.T) string {
	t.Helper()
	dir := temp_repo.NewRepo(t)
	temp_repo.WriteFile(t, dir, "VERSION", "1.0.0\n")
	temp_repo.WriteFile(t, dir, "Cargo.toml", "version = \"1.0.0\"\n")
	temp_repo.RunGit(t, dir, "add", "VERSION", "Cargo.toml")
	temp_repo.RunGit(t, dir, "commit", "-m", "chore: version")
	return dir
}

const cargoMention = "Cargo.toml:1  version = \"1.0.0\""

func patchRelease(dir string, stub *stubSelector) *ReleaseCommand {
	cmd := &ReleaseCommand{cmdIO: cmdIO{Out: &strings.Builder{}, Err: &strings.Builder{}, UI: stub, Repo: git.Repo{Dir: dir}}}
	cmd.Args.Bump = "patch"
	return cmd
}

func gitLine(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return strings.TrimSpace(temp_repo.RunGit(t, dir, args...))
}

// REGRESSION: a release commit that failed left the bump behind, so the next
// release skipped a version.
func TestReleaseCommand_FailedCommitPutsTheFilesBack(t *testing.T) {
	t.Parallel()
	dir := newReleasableRepo(t)
	head := gitLine(t, dir, "rev-parse", "HEAD")
	temp_repo.WriteFile(t, dir, "README.md", "edited\n")
	hooks := filepath.Join(dir, ".git", "hooks")
	require.NoError(t, os.MkdirAll(hooks, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\nexit 1\n"), 0o755))

	cmd := patchRelease(dir, &stubSelector{
		selectAnswers:      []string{dirtyStashOption("release")},
		multiSelectAnswers: [][]string{{cargoMention}},
	})
	require.Error(t, cmd.Execute(nil), "git commit")

	assert.Equal(t, gitLine(t, dir, "rev-parse", "HEAD"), head)
	assert.Equal(t, gitLine(t, dir, "status", "--porcelain"), "M README.md")
	assert.Equal(t, gitLine(t, dir, "stash", "list"), "")
	assert.Equal(t, readFileIn(t, dir, "VERSION"), "1.0.0\n")
	assert.Equal(t, readFileIn(t, dir, "Cargo.toml"), "version = \"1.0.0\"\n")
}

// A VERSION git doesn't know yet can't be put back from HEAD.
func TestReleaseCommand_FailedCommitKeepsAnUntrackedVersion(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.WriteFile(t, dir, "VERSION", "# mine\n1.0.0\n")
	temp_repo.RunGit(t, dir, "config", "user.useConfigOnly", "true")
	temp_repo.RunGit(t, dir, "config", "commit.gpgsign", "true")
	temp_repo.RunGit(t, dir, "config", "gpg.program", "false")

	require.Error(t, patchRelease(dir, &stubSelector{}).Execute(nil), "git commit")
	assert.Equal(t, gitLine(t, dir, "status", "--porcelain"), "?? VERSION")
	assert.Equal(t, readFileIn(t, dir, "VERSION"), "# mine\n1.0.0\n")
}

// Ctrl-C can stop git after it has made the commit.
func TestReleaseCommand_InterruptedCommitIsTakenBack(t *testing.T) {
	for name, script := range map[string]string{
		"before the commit": "kill -INT $PPID; sleep 0.2; exit 130",
		"after the commit":  "\"$git\" \"$@\"; kill -INT $PPID; sleep 0.2; exit 130",
		"unnoticed by git":  "\"$git\" \"$@\"; kill -INT $PPID; sleep 0.2; exit 0",
	} {
		t.Run(name, func(t *testing.T) {
			dir := newReleasableRepo(t)
			head := gitLine(t, dir, "rev-parse", "HEAD")
			shimGitSubcommand(t, "commit", script)
			err := patchRelease(dir, &stubSelector{multiSelectAnswers: [][]string{{cargoMention}}}).Execute(nil)
			assert.That(t, errors.Is(err, ui.ErrCancelled), "got %v", err)
			assert.Equal(t, gitLine(t, dir, "rev-parse", "HEAD"), head)
			assert.Equal(t, gitLine(t, dir, "status", "--porcelain"), "")
			assert.Equal(t, gitLine(t, dir, "tag", "--list"), "")
		})
	}
}

func TestReleaseCommand_InterruptedTagIsTakenBack(t *testing.T) {
	for name, exit := range map[string]string{"reported by git": "130", "unnoticed by git": "0"} {
		t.Run(name, func(t *testing.T) {
			dir := newReleasableRepo(t)
			temp_repo.WriteFile(t, dir, "VERSION", "# tags: foo\n1.0.0\n")
			temp_repo.RunGit(t, dir, "commit", "-am", "chore: tags")
			head := gitLine(t, dir, "rev-parse", "HEAD")
			// the second tag is made either way
			shimGitSubcommand(t, "foo/v1.0.1", `case "$*" in *" -a "*) "$git" "$@"; kill -INT $PPID; sleep 0.2; exit `+exit+` ;; esac`)
			err := patchRelease(dir, &stubSelector{multiSelectAnswers: [][]string{nil}}).Execute(nil)
			assert.That(t, errors.Is(err, ui.ErrCancelled), "got %v", err)
			assert.Equal(t, gitLine(t, dir, "rev-parse", "HEAD"), head)
			assert.Equal(t, gitLine(t, dir, "status", "--porcelain"), "")
			assert.Equal(t, gitLine(t, dir, "for-each-ref", "refs/tags"), "")
		})
	}
}

// Stashing or discarding the changes can take the VERSION away with them.
func TestReleaseCommand_RefusesANewVersionInADirtyTree(t *testing.T) {
	t.Parallel()
	for _, add := range [][]string{{"add", "VERSION"}, {"add", "README.md"}} {
		dir := temp_repo.NewRepo(t)
		temp_repo.WriteFile(t, dir, "VERSION", "1.0.0\n")
		temp_repo.WriteFile(t, dir, "README.md", "edited\n")
		temp_repo.RunGit(t, dir, add...)
		before := gitLine(t, dir, "status", "--porcelain")
		stub := &stubSelector{}
		require.Error(t, patchRelease(dir, stub).Execute(nil), "VERSION is not committed yet")
		assert.Len(t, stub.selectCalls, 0)
		assert.Equal(t, gitLine(t, dir, "status", "--porcelain"), before)
	}
}

// A cancel is never printed, so a failed rollback has to be an ordinary error.
func TestReleaseCommand_FailedRollbackIsReported(t *testing.T) {
	dir := newReleasableRepo(t)
	shimGitSubcommand(t, "commit", "kill -INT $PPID; sleep 0.2; exit 130")
	failGitSubcommand(t, "reset")
	err := patchRelease(dir, &stubSelector{multiSelectAnswers: [][]string{nil}}).Execute(nil)
	require.Error(t, err, "undoing the release failed")
	assert.That(t, !errors.Is(err, ui.ErrCancelled), "reported as a cancel")
}

// The undo command that a release prints must keep the changes it had stashed.
func TestUndoRelease_KeepsLocalChanges(t *testing.T) {
	t.Parallel()
	dir := newReleasableRepo(t)
	temp_repo.WriteFile(t, dir, "README.md", "edited\n")
	cmd := patchRelease(dir, &stubSelector{selectAnswers: []string{dirtyStashOption("release")}, multiSelectAnswers: [][]string{nil}})
	require.NoError(t, cmd.Execute(nil))
	undo := exec.Command("sh", "-ec", undoRelease([]string{"v1.0.1"}))
	undo.Dir = dir
	out, err := undo.CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Equal(t, readFileIn(t, dir, "VERSION"), "1.0.0\n")
	assert.Equal(t, readFileIn(t, dir, "README.md"), "edited\n")
}

func TestReleaseCommand_InterruptedScanChangesNothing(t *testing.T) {
	for name, exit := range map[string]string{"reported by git": "130", "unnoticed by git": "0"} {
		t.Run(name, func(t *testing.T) {
			dir := newReleasableRepo(t)
			called := filepath.Join(t.TempDir(), "commit")
			shimGitSubcommand(t, "ls-tree", "\"$git\" \"$@\"; kill -INT $PPID; sleep 0.2; exit "+exit)
			shimGitSubcommand(t, "commit", "touch "+called)
			stub := &stubSelector{}
			err := patchRelease(dir, stub).Execute(nil)
			assert.That(t, errors.Is(err, ui.ErrCancelled), "got %v", err)
			assert.Len(t, stub.multiSelectCalls, 0, "asked about the mentions after ctrl-c")
			_, err = os.Stat(called)
			assert.That(t, os.IsNotExist(err), "no commit was tried")
			assert.Equal(t, gitLine(t, dir, "status", "--porcelain"), "")
		})
	}
}

// REGRESSION: ctrl-c in the mention picker released anyway, and by then the
// uncommitted changes had been discarded.
func TestReleaseCommand_InterruptedMentionPickerChangesNothing(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{
		dirtyStashOption("release"),
		discardLabel(dirty.Plan{Tracked: []string{"README.md"}, Untracked: []string{"new.txt"}},
			dirty.Options{Tracked: true, Untracked: true}),
	} {
		dir := newReleasableRepo(t)
		head := gitLine(t, dir, "rev-parse", "HEAD")
		temp_repo.WriteFile(t, dir, "README.md", "edited\n")
		temp_repo.WriteFile(t, dir, "new.txt", "new\n")
		before := gitLine(t, dir, "status", "--porcelain")
		err := patchRelease(dir, &stubSelector{
			selectAnswers:   []string{answer},
			multiSelectErrs: []error{ui.ErrInterrupted},
		}).Execute(nil)
		assert.That(t, errors.Is(err, ui.ErrCancelled), "got %v", err)
		assert.Equal(t, gitLine(t, dir, "rev-parse", "HEAD"), head, answer)
		assert.Equal(t, gitLine(t, dir, "tag", "--list"), "", answer)
		assert.Equal(t, gitLine(t, dir, "stash", "list"), "", answer)
		assert.Equal(t, gitLine(t, dir, "status", "--porcelain"), before, answer)
		assert.Equal(t, readFileIn(t, dir, "README.md"), "edited\n", answer)
	}
}

// Mentions are picked before uncommitted changes are stashed or discarded, but
// edited afterwards, when the files match HEAD.
func TestReleaseCommand_OffersTheCommittedMentions(t *testing.T) {
	t.Parallel()
	dir := newReleasableRepo(t)
	temp_repo.CreateCommit(t, dir, "gone.txt", "\n\nversion 1.0.0\n", "chore: add")
	temp_repo.CreateCommit(t, dir, "old.txt", "a version, 1.0.0\n", "chore: add")
	temp_repo.WriteFile(t, dir, "Cargo.toml", "# version 1.0.0, uncommitted\n\nversion = \"1.0.0\"\n")
	temp_repo.WriteFile(t, dir, "staged.txt", "version 1.0.0\n")
	temp_repo.RunGit(t, dir, "add", "staged.txt")
	temp_repo.RunGit(t, dir, "rm", "-q", "gone.txt")
	temp_repo.RunGit(t, dir, "mv", "old.txt", "renamed.txt")

	want := []string{cargoMention, "gone.txt:3  version 1.0.0", "old.txt:1  a version, 1.0.0"}
	stub := &stubSelector{selectAnswers: []string{dirtyStashOption("release")}, multiSelectAnswers: [][]string{want[1:]}}
	require.NoError(t, patchRelease(dir, stub).Execute(nil))
	require.Len(t, stub.multiSelectCalls, 1)
	assert.EqualArrays(t, stub.multiSelectCalls[0].Options, want)
	assert.Equal(t, temp_repo.RunGit(t, dir, "show", "HEAD:gone.txt"), "\n\nversion 1.0.1\n")
	assert.Equal(t, gitLine(t, dir, "show", "HEAD:old.txt"), "a version, 1.0.1")
	assert.Equal(t, gitLine(t, dir, "show", "HEAD:Cargo.toml"), "version = \"1.0.0\"")
}

// REGRESSION: the version was read from the file rather than from HEAD, so an
// uncommitted edit of VERSION was bumped.
func TestReleaseCommand_BumpsTheCommittedVersion(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{
		dirtyStashOption("release"),
		discardLabel(dirty.Plan{Tracked: []string{"VERSION"}}, dirty.Options{Tracked: true, Untracked: true}),
	} {
		dir := newReleasableRepo(t)
		temp_repo.WriteFile(t, dir, "VERSION", "# tags: foo\n7.0.0\n")
		cmd := patchRelease(dir, &stubSelector{selectAnswers: []string{answer}, multiSelectAnswers: [][]string{nil}})
		require.NoError(t, cmd.Execute(nil))
		assert.Equal(t, gitLine(t, dir, "tag", "--list"), "v1.0.1", answer)
		assert.Equal(t, gitLine(t, dir, "show", "HEAD:VERSION"), "1.0.1", answer)
	}
}

// REGRESSION: from a subdirectory, mentions of the version outside it were missed.
func TestReleaseCommand_FromASubdirectory(t *testing.T) {
	t.Parallel()
	dir := newReleasableRepo(t)
	sub := filepath.Join(dir, "sub")
	require.NoError(t, os.Mkdir(sub, 0o755))
	require.NoError(t, patchRelease(sub, &stubSelector{multiSelectAnswers: [][]string{{cargoMention}}}).Execute(nil))
	assert.Equal(t, gitLine(t, dir, "show", "HEAD:Cargo.toml"), "version = \"1.0.1\"")
	assert.Equal(t, gitLine(t, dir, "status", "--porcelain"), "")
}

// REGRESSION: git quotes a name that contains a quote, and a space at the start was
// trimmed, so the file wasn't found.
func TestScanVersionMentions_OddName(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, ` a "b".toml`, "version = \"1.0.0\"\n", "chore: add")
	mentions, err := scanVersionMentions(git.Repo{Dir: dir}, dir, "1.0.0", nil)
	require.NoError(t, err)
	require.Len(t, mentions, 1)
	assert.Equal(t, mentions[0].path, ` a "b".toml`)
}

// REGRESSION: a longer version that contains the current one was changed too.
func TestRewriteLines_LeavesLongerVersionsAlone(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	temp_repo.WriteFile(t, dir, "f", "version 1.0.0, not 11.0.0, 1.0.01 or 1.0.0.1, but \"1.0.0\" 1.0.0\nversion 1.0.0")
	require.NoError(t, rewriteLines(filepath.Join(dir, "f"), []int{1}, "1.0.0", "1.0.1"))
	assert.Equal(t, readFileIn(t, dir, "f"), "version 1.0.1, not 11.0.0, 1.0.01 or 1.0.0.1, but \"1.0.1\" 1.0.1\nversion 1.0.0")
}
