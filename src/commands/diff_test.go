package commands

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
)

// runDiff executes `gg diff` against repo and returns the captured output.
func runDiff(t *testing.T, repo git.Repo) string {
	t.Helper()

	var buf bytes.Buffer
	cmd := &DiffCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}}
	require.NoError(t, cmd.Execute(nil))
	return buf.String()
}

func TestDiffCommand_ModifiedFile(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "hello\n", "chore: add a")
	temp_repo.WriteFile(t, dir, "a.txt", "hello world\n")
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	assert.ContainsString(t, out, "a.txt")
}

func TestDiffCommand_UntrackedOnlyShowsUntracked(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "tracked.txt", "v1\n", "chore: add tracked")
	// untracked file -- git diff (working vs index) ignores it, --cached
	// shows nothing either, so the cascade lands on the untracked level
	// (which sits before head) and surfaces the untracked file.
	temp_repo.WriteFile(t, dir, "new.txt", "fresh\n")
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	assert.ContainsString(t, out, "--- untracked ---")
	assert.ContainsString(t, out, "new.txt")
}

func TestDiffCommand_DeletedFile(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "doomed.txt", "bye\n", "chore: add doomed")
	require.NoError(t, os.Remove(filepath.Join(dir, "doomed.txt")))
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	assert.ContainsString(t, out, "doomed.txt")
}

func TestDiffCommand_ModeChange(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "script.sh", "echo hi\n", "chore: add script")
	require.NoError(t, os.Chmod(filepath.Join(dir, "script.sh"), 0o755))
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	assert.ContainsString(t, out, "script.sh")
}

func TestDiffCommand_Rename(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "old.txt", "content\n", "chore: add old")
	temp_repo.RunGit(t, dir, "mv", "old.txt", "new.txt")
	repo := git.Repo{Dir: dir}

	// just exercise parity -- compact-summary may render this as add+del or
	// as a rename depending on git's similarity heuristic; either way both
	// backends must agree.
	_ = runDiff(t, repo)
}

func TestDiffCommand_BinaryModified(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	bin := []byte{0x00, 0x01, 0x02, 0x03, 0xff, 0xfe, 0x7f, 0x00}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "blob.bin"), bin, 0o644))
	temp_repo.RunGit(t, dir, "add", "blob.bin")
	temp_repo.RunGit(t, dir, "commit", "-m", "chore: add blob")
	bin2 := []byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x11, 0x22, 0x33}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "blob.bin"), bin2, 0o644))
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	assert.ContainsString(t, out, "blob.bin")
}

func TestDiffCommand_MultiFileMix(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "keep.txt", "one\ntwo\nthree\n", "chore: add keep")
	temp_repo.CreateCommit(t, dir, "drop.txt", "gone\n", "chore: add drop")
	temp_repo.WriteFile(t, dir, "keep.txt", "one\ntwo\nthree\nfour\n")
	require.NoError(t, os.Remove(filepath.Join(dir, "drop.txt")))
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	assert.ContainsString(t, out, "keep.txt")
	assert.ContainsString(t, out, "drop.txt")
}

// when there are no unstaged changes but staged changes exist, fall back
// to the --cached diff.
func TestDiffCommand_StagedOnlyFallsBackToCached(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	// modify and stage; working tree now matches the index, so unstaged
	// diff is empty and we cascade to --cached.
	temp_repo.WriteFile(t, dir, "a.txt", "v2 staged\n")
	temp_repo.RunGit(t, dir, "add", "a.txt")
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	assert.ContainsString(t, out, "a.txt")
	assert.That(t, out != "", "expected --cached fallback to produce non-empty output")
}

// when the tree is fully clean, fall back to HEAD~1..HEAD.
func TestDiffCommand_CleanFallsBackToLastCommit(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "first.txt", "first\n", "chore: add first")
	temp_repo.CreateCommit(t, dir, "second.txt", "second\n", "chore: add second")
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	// HEAD~1..HEAD should show the second commit's file.
	assert.ContainsString(t, out, "second.txt")
	assert.That(t, !contains(out, "first.txt"), "first.txt was added in HEAD~1, should not appear in HEAD~1..HEAD")
}

// edge case: single-commit repo with clean tree -- HEAD~1 doesn't exist, so
// the cascade falls off the end and returns empty. parity must still hold.
func TestDiffCommand_CleanSingleCommitRepoIsEmpty(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t) // creates one initial "chore: init" commit
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	assert.Equal(t, out, "")
}

// unstaged changes win over staged changes in the cascade.
func TestDiffCommand_UnstagedWinsOverStaged(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	temp_repo.CreateCommit(t, dir, "b.txt", "v1\n", "chore: add b")
	// stage a change to a.txt, then leave a further unstaged change to b.txt
	temp_repo.WriteFile(t, dir, "a.txt", "v2 staged\n")
	temp_repo.RunGit(t, dir, "add", "a.txt")
	temp_repo.WriteFile(t, dir, "b.txt", "v2 unstaged\n")
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	// working-tree diff shows only b.txt (a.txt working = a.txt index).
	assert.ContainsString(t, out, "b.txt")
	assert.That(t, !contains(out, "a.txt"), "a.txt is staged-only, should not appear in unstaged diff")
}

func TestDiffCommand_WithColor(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "hello\n", "chore: add a")
	temp_repo.WriteFile(t, dir, "a.txt", "hello world\n")
	repo := git.Repo{Dir: dir}

	out := runDiff(t, repo)
	assert.That(t, len(out) > 0, "expected non-empty output with FORCE_COLOR")
}

func TestDiffCommand_RejectsArgs(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	repo := git.Repo{Dir: dir}
	var buf bytes.Buffer
	cmd := &DiffCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}}
	err := cmd.Execute([]string{"unexpected"})
	assert.That(t, err != nil, "expected error for positional args")
}

func TestDiffCommand_WatchRequiresTTY(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)

	interval := watchInterval(2 * time.Second)
	cmd := &DiffCommand{
		cmdIO: cmdIO{Out: &strings.Builder{}, Repo: git.Repo{Dir: dir}},
		Watch: &interval,
	}
	err := cmd.Execute(nil)

	assert.Error(t, err, assert.AnyError, "watch without tty should error")
	assert.ContainsString(t, err.Error(), "tty")
}

func TestDiffCommand_RejectsUnknownLevel(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	var buf bytes.Buffer
	cmd := &DiffCommand{
		cmdIO: cmdIO{Out: &buf, Repo: git.Repo{Dir: dir}},
		Args:  diffArgs{Level: "bogus"},
	}
	err := cmd.Execute(nil)
	assert.Error(t, err, `unknown diff level "bogus" (known: work, index, untracked, head)`)
}

func TestCollectDiff_Work(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	temp_repo.WriteFile(t, dir, "a.txt", "v2\n")

	cmd := &DiffCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}}
	out, err := cmd.collectDiff("work")
	require.NoError(t, err)
	assert.ContainsString(t, out, "a.txt")
}

func TestCollectDiff_Index(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	temp_repo.WriteFile(t, dir, "a.txt", "v2\n")
	temp_repo.RunGit(t, dir, "add", "a.txt")

	cmd := &DiffCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}}
	out, err := cmd.collectDiff("index")
	require.NoError(t, err)
	assert.ContainsString(t, out, "a.txt")
}

func TestCollectDiff_Head(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	temp_repo.CreateCommit(t, dir, "b.txt", "v1\n", "chore: add b")

	cmd := &DiffCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}}
	out, err := cmd.collectDiff("head")
	require.NoError(t, err)
	assert.ContainsString(t, out, "b.txt")
}

func TestCollectOutput_WithMode(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	temp_repo.WriteFile(t, dir, "a.txt", "v2\n")
	temp_repo.RunGit(t, dir, "add", "a.txt")
	// unstaged is empty (work == index), but mode=index forces that level
	cmd := &DiffCommand{
		cmdIO: cmdIO{Repo: git.Repo{Dir: dir}},
		Args:  diffArgs{Level: "index"},
	}
	out, level, err := cmd.collectOutput()
	require.NoError(t, err)
	assert.Equal(t, level, "index")
	assert.ContainsString(t, out, "a.txt")
}

func TestCollectOutput_CascadeReturnsLevel(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	temp_repo.WriteFile(t, dir, "a.txt", "v2\n")

	cmd := &DiffCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}}
	out, level, err := cmd.collectOutput()
	require.NoError(t, err)
	assert.Equal(t, level, "work")
	assert.ContainsString(t, out, "a.txt")
}

func contains(haystack, needle string) bool {
	return bytes.Contains([]byte(haystack), []byte(needle))
}

func TestDiffCommand_UntrackedSection_TextFile(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "tracked.txt", "v1\n", "chore: add tracked")
	temp_repo.WriteFile(t, dir, "fresh.txt", "one\ntwo\nthree\n")
	repo := git.Repo{Dir: dir}

	var buf bytes.Buffer
	cmd := &DiffCommand{
		cmdIO: cmdIO{Out: &buf, Repo: repo},
		Args:  diffArgs{Level: "untracked"},
	}
	require.NoError(t, cmd.Execute(nil))
	out := buf.String()
	assert.ContainsString(t, out, "--- untracked ---")
	assert.ContainsString(t, out, "fresh.txt")
	assert.ContainsString(t, out, "(+3,-0)")
}

// REGRESSION: from a subdirectory, untracked files outside it were left out, and a
// name that starts with a space was trimmed.
func TestDiffCommand_UntrackedFromASubdirectory(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o755))
	temp_repo.WriteFile(t, dir, "top.txt", "a\nb\n")
	temp_repo.WriteFile(t, dir, "sub/below.txt", "c\n")
	show := func(dir string) string {
		var out strings.Builder
		cmd := &DiffCommand{cmdIO: cmdIO{Out: &out, Repo: git.Repo{Dir: dir}}}
		cmd.Args.Level = "untracked"
		require.NoError(t, cmd.Execute(nil))
		return out.String()
	}
	temp_repo.WriteFile(t, dir, " a.txt", "d\n")
	assert.ContainsString(t, show(dir), "top.txt")
	assert.That(t, !strings.Contains(show(dir), "???"), "a file couldn't be read: %s", show(dir))
	assert.Equal(t, show(filepath.Join(dir, "sub")), show(dir))
}

// REGRESSION: git quotes a name that contains a quote, and the counts were stored
// under the quoted name.
func TestNumstats_QuotedName(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	const name = `a "b".txt`
	temp_repo.CreateCommit(t, dir, name, "a\n", "chore: add")
	temp_repo.WriteFile(t, dir, name, "a\nb\n")
	assert.Equal(t, numstats(git.Repo{Dir: dir})[name], numstat{added: 1})
}

func TestDiffCommand_UntrackedSection_Binary(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	bin := []byte{0x00, 0x01, 0x02, 0xff}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "blob.bin"), bin, 0o644))
	repo := git.Repo{Dir: dir}

	var buf bytes.Buffer
	cmd := &DiffCommand{
		cmdIO: cmdIO{Out: &buf, Repo: repo},
		Args:  diffArgs{Level: "untracked"},
	}
	require.NoError(t, cmd.Execute(nil))
	out := buf.String()
	assert.ContainsString(t, out, "--- untracked ---")
	assert.ContainsString(t, out, "blob.bin")
	assert.ContainsString(t, out, "(Bin)")
}

func TestDiffCommand_NoUntrackedInAutoMode(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	temp_repo.WriteFile(t, dir, "a.txt", "v2\n")
	temp_repo.WriteFile(t, dir, "fresh.txt", "x\n")
	repo := git.Repo{Dir: dir}

	var buf bytes.Buffer
	cmd := &DiffCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}}
	require.NoError(t, cmd.Execute(nil))
	out := buf.String()
	assert.That(t, !contains(out, "--- untracked ---"), "auto mode must not show untracked section")
	assert.That(t, !contains(out, "fresh.txt"), "fresh.txt is untracked, should not appear in auto cascade")
}

func TestDiffCommand_UntrackedSection_OnlyMode(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "tracked.txt", "v1\n", "chore: add tracked")
	temp_repo.WriteFile(t, dir, "tracked.txt", "v2\n") // work change
	temp_repo.WriteFile(t, dir, "new.txt", "x\n")

	var buf bytes.Buffer
	cmd := &DiffCommand{
		cmdIO: cmdIO{Out: &buf, Repo: git.Repo{Dir: dir}},
		Args:  diffArgs{Level: "untracked"},
	}
	require.NoError(t, cmd.Execute(nil))
	out := buf.String()
	assert.ContainsString(t, out, "--- untracked ---")
	assert.ContainsString(t, out, "new.txt")
	assert.That(t, !contains(out, "--- work ---"), "mode=untracked must not show work section")
	assert.That(t, !contains(out, "tracked.txt"), "mode=untracked must not show tracked diff")
}

func TestDiffCommand_UntrackedSection_NoneWhenAllTracked(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	temp_repo.WriteFile(t, dir, "a.txt", "v2\n")

	var buf bytes.Buffer
	cmd := &DiffCommand{cmdIO: cmdIO{Out: &buf, Repo: git.Repo{Dir: dir}}}
	require.NoError(t, cmd.Execute(nil))
	out := buf.String()
	assert.That(t, !contains(out, "--- untracked ---"), "no untracked files -> no untracked section")
}

// Regression: a clean tree (no work/index changes) with only untracked files
// must surface those untracked files in the auto cascade rather than falling
// through to the HEAD~1..HEAD diff, which misleadingly reads as "no changes".
func TestDiffCommand_UntrackedInAutoMode_WhenNoTrackedChanges(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "v1\n", "chore: add a")
	temp_repo.CreateCommit(t, dir, "b.txt", "v1\n", "chore: add b")
	temp_repo.WriteFile(t, dir, "fresh.txt", "x\n")
	repo := git.Repo{Dir: dir}

	var buf bytes.Buffer
	cmd := &DiffCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}}
	require.NoError(t, cmd.Execute(nil))
	out := buf.String()
	assert.ContainsString(t, out, "--- untracked ---")
	assert.ContainsString(t, out, "fresh.txt")
	assert.That(t, !contains(out, "--- head ---"), "untracked present -> cascade must not fall to head")
}

func TestCountUntrackedLines_Text(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	require.NoError(t, os.WriteFile(p, []byte("a\nb\nc\n"), 0o644))
	n := countUntrackedLines(p, 1*time.Second)
	assert.Equal(t, n.added, 3)
	assert.That(t, !n.binary && !n.unknown, "expected plain numstat")
}

func TestCountUntrackedLines_TextNoTrailingNewline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	require.NoError(t, os.WriteFile(p, []byte("a\nb\nc"), 0o644))
	n := countUntrackedLines(p, 1*time.Second)
	assert.Equal(t, n.added, 3)
}

func TestCountUntrackedLines_Binary(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "f.bin")
	require.NoError(t, os.WriteFile(p, []byte{0x00, 0x01, 0x02}, 0o644))
	n := countUntrackedLines(p, 1*time.Second)
	assert.That(t, n.binary, "expected binary flag")
}

func TestCountUntrackedLines_Empty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "f.txt")
	require.NoError(t, os.WriteFile(p, nil, 0o644))
	n := countUntrackedLines(p, 1*time.Second)
	assert.Equal(t, n.added, 0)
	assert.That(t, !n.binary && !n.unknown, "empty text file is a 0-line plain entry")
}

func TestCountUntrackedLines_MissingFileIsUnknown(t *testing.T) {
	t.Parallel()
	n := countUntrackedLines("/nonexistent/path/should/not/exist", 1*time.Second)
	assert.That(t, n.unknown, "missing file -> unknown")
}
