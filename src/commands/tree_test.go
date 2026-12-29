package commands

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
	"github.com/lczyk/gitgum/src/litescreen"
)

func TestHandleWatchKey(t *testing.T) {
	const screenH = 24 // page = 22

	type expected struct {
		offset   int
		tailMode bool
		alive    bool
	}

	cases := []struct {
		name      string
		startOff  int
		startTail bool
		ev        *tcell.EventKey
		want      expected
	}{
		{"j moves down + drops tail", 5, true,
			tcell.NewEventKey(tcell.KeyRune, 'j', tcell.ModNone),
			expected{6, false, true}},
		{"down arrow same as j", 5, true,
			tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone),
			expected{6, false, true}},
		{"k moves up + drops tail", 5, true,
			tcell.NewEventKey(tcell.KeyRune, 'k', tcell.ModNone),
			expected{4, false, true}},
		{"up arrow same as k", 5, true,
			tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone),
			expected{4, false, true}},
		{"g jumps to top + drops tail", 5, true,
			tcell.NewEventKey(tcell.KeyRune, 'g', tcell.ModNone),
			expected{0, false, true}},
		{"Home same as g", 5, true,
			tcell.NewEventKey(tcell.KeyHome, 0, tcell.ModNone),
			expected{0, false, true}},
		{"G re-engages tail", 5, false,
			tcell.NewEventKey(tcell.KeyRune, 'G', tcell.ModNone),
			expected{5, true, true}}, // offset preserved; redraw will snap
		{"End same as G", 5, false,
			tcell.NewEventKey(tcell.KeyEnd, 0, tcell.ModNone),
			expected{5, true, true}},
		{"PgDn jumps page", 0, true,
			tcell.NewEventKey(tcell.KeyPgDn, 0, tcell.ModNone),
			expected{22, false, true}},
		{"Ctrl-D same as PgDn", 0, true,
			tcell.NewEventKey(tcell.KeyCtrlD, 0, tcell.ModNone),
			expected{22, false, true}},
		{"Space pages down", 0, true,
			tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone),
			expected{22, false, true}},
		{"PgUp jumps page back", 30, false,
			tcell.NewEventKey(tcell.KeyPgUp, 0, tcell.ModNone),
			expected{8, false, true}},
		{"Ctrl-U same as PgUp", 30, false,
			tcell.NewEventKey(tcell.KeyCtrlU, 0, tcell.ModNone),
			expected{8, false, true}},
		{"q exits", 5, false,
			tcell.NewEventKey(tcell.KeyRune, 'q', tcell.ModNone),
			expected{5, false, false}},
		{"Esc exits", 5, false,
			tcell.NewEventKey(tcell.KeyEscape, 0, tcell.ModNone),
			expected{5, false, false}},
		{"Ctrl-C exits", 5, false,
			tcell.NewEventKey(tcell.KeyCtrlC, 0, tcell.ModNone),
			expected{5, false, false}},
		{"unknown key no-op", 5, true,
			tcell.NewEventKey(tcell.KeyRune, 'z', tcell.ModNone),
			expected{5, true, true}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			off := tc.startOff
			tail := tc.startTail
			alive := handleWatchKey(tc.ev, &off, &tail, screenH)
			assert.Equal(t, off, tc.want.offset)
			assert.Equal(t, tail, tc.want.tailMode)
			assert.Equal(t, alive, tc.want.alive)
		})
	}
}

func TestSnapshotRefs(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "a\n", "chore: Add A")
	cmd := &TreeCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}}

	first, err := cmd.snapshotRefs()
	require.NoError(t, err)
	assert.That(t, first != "", "snapshot should be non-empty")

	// no ref change -> identical fingerprint
	second, err := cmd.snapshotRefs()
	require.NoError(t, err)
	assert.Equal(t, first, second)

	// new commit -> fingerprint changes
	temp_repo.CreateCommit(t, dir, "b.txt", "b\n", "chore: Add B")
	third, err := cmd.snapshotRefs()
	require.NoError(t, err)
	assert.That(t, first != third, "snapshot should change after new commit")

	// A ref appears, HEAD stays put.
	temp_repo.RunGit(t, dir, "branch", "other")
	withBranch, err := cmd.snapshotRefs()
	require.NoError(t, err)
	assert.That(t, third != withBranch, "snapshot should change when only a ref changes")
	third = withBranch

	// HEAD moves, no ref does: a detached checkout still has to trigger a
	// re-render, or the view keeps floating the old HEAD.
	temp_repo.RunGit(t, dir, "checkout", "--detach", "HEAD~1")
	fourth, err := cmd.snapshotRefs()
	require.NoError(t, err)
	assert.That(t, third != fourth, "snapshot should change when only HEAD moves")
}

// page-size clamp: tiny screens fall back to page=1 so PgDn / PgUp don't
// stall on weird geometries.
func TestHandleWatchKey_TinyScreen(t *testing.T) {
	off := 0
	tail := false
	handleWatchKey(tcell.NewEventKey(tcell.KeyPgDn, 0, tcell.ModNone), &off, &tail, 1)
	assert.Equal(t, off, 1) // page clamped to 1
}

func TestTreeCommand_Execute(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "a\n", "chore: Add A")
	temp_repo.RunGit(t, dir, "checkout", "-b", "feature")
	temp_repo.CreateCommit(t, dir, "b.txt", "b\n", "chore: Add B on feature")
	temp_repo.RunGit(t, dir, "checkout", "main")
	temp_repo.CreateCommit(t, dir, "c.txt", "c\n", "chore: Add C on main")
	repo := git.Repo{Dir: dir}

	t.Run("shows every branch", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		cmd := &TreeCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}}
		err := cmd.Execute(nil)
		require.NoError(t, err)

		out := buf.String()
		assert.ContainsString(t, out, "chore: Add A")
		assert.ContainsString(t, out, "(feature) chore: Add B on feature")
		assert.ContainsString(t, out, "(HEAD -> main) chore: Add C on main")
	})

	t.Run("default order: oldest at top, newest at bottom", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		cmd := &TreeCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}}
		err := cmd.Execute(nil)
		require.NoError(t, err)

		out := buf.String()
		idxInitial := strings.Index(out, "chore: init")
		idxA := strings.Index(out, "chore: Add A")
		idxC := strings.Index(out, "chore: Add C on main")
		assert.That(t, idxInitial >= 0 && idxA >= 0 && idxC >= 0, "all three commits should appear")
		assert.That(t, idxInitial < idxA, "initial commit should come before Add A (oldest first)")
		assert.That(t, idxA < idxC, "Add A should come before Add C on main (newest last)")
	})
}

func backdatedCommit(t testing.TB, dir, msg, date string) {
	t.Helper()
	cmd := exec.Command("git", "commit", "--allow-empty", "-m", msg, "--date", date)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+date)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git commit failed: ", string(out))
}

// countRepo has 24 commits on main, one a day, and a side branch whose two
// commits are dated between main's last three -- so "the newest N" has to be
// picked by date across branches, not along the checked-out one.
func countRepo(t *testing.T) git.Repo {
	t.Helper()
	dir := temp_repo.NewRepo(t)
	for day := 1; day <= 22; day++ {
		backdatedCommit(t, dir, fmt.Sprintf("chore: main %02d", day), fmt.Sprintf("2020-06-%02dT12:00:00+0000", day))
	}
	temp_repo.RunGit(t, dir, "checkout", "-b", "side")
	backdatedCommit(t, dir, "chore: side 1", "2020-06-23T06:00:00+0000")
	backdatedCommit(t, dir, "chore: side 2", "2020-06-24T06:00:00+0000")
	temp_repo.RunGit(t, dir, "checkout", "main")
	backdatedCommit(t, dir, "chore: main 23", "2020-06-23T12:00:00+0000")
	backdatedCommit(t, dir, "chore: main 24", "2020-06-24T12:00:00+0000")
	return git.Repo{Dir: dir}
}

// nodeSubjects returns the subject of every commit row, top to bottom, with
// graph glyphs and decorations dropped.
func nodeSubjects(lines []string) []string {
	var out []string
	for _, l := range lines {
		_, label, ok := strings.Cut(l, "* ")
		if !ok {
			continue
		}
		label = strings.TrimLeft(label, "| ")
		if _, rest, ok := strings.Cut(label, ") "); ok && strings.HasPrefix(label, "(") {
			label = rest
		}
		out = append(out, label)
	}
	return out
}

func TestTreeCommand_Count(t *testing.T) {
	repo := countRepo(t) // 27 commits with the init commit
	run := func(t *testing.T, n commitCount) []string {
		t.Helper()
		return nodeSubjects(treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: repo}, Count: n}))
	}

	t.Run("unset shows the newest 20", func(t *testing.T) {
		got := run(t, 0)
		require.Equal(t, len(got), 20)
		// 4 commits are newer than main 22, so 16 more reach back to main 07.
		assert.Equal(t, got[0], "chore: main 07")
		assert.Equal(t, got[len(got)-1], "chore: main 24")
	})

	t.Run("newest N are picked by date across branches", func(t *testing.T) {
		assert.EqualArrays(t, run(t, 3), []string{"chore: side 2", "chore: main 23", "chore: main 24"})
	})

	t.Run("-1 shows everything", func(t *testing.T) {
		got := run(t, -1)
		require.Equal(t, len(got), 27)
		assert.Equal(t, got[0], "chore: init")
	})

	t.Run("more than there is shows everything", func(t *testing.T) {
		assert.Equal(t, len(run(t, 500)), 27)
	})
}

// The window is cut so that a commit in it has all its children in it too.
// Here the parent is dated after one of its children, so going purely by date
// would show it in that child's place.
func TestTreeCommand_CountKeepsChildrenWithParents(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	backdatedCommit(t, dir, "chore: parent", "2020-06-10T12:00:00+0000")
	temp_repo.RunGit(t, dir, "checkout", "-b", "late")
	backdatedCommit(t, dir, "chore: child dated before its parent", "2020-06-05T12:00:00+0000")
	temp_repo.RunGit(t, dir, "checkout", "main")
	backdatedCommit(t, dir, "chore: newest child", "2020-06-11T12:00:00+0000")

	lines := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}, Count: 2})
	assert.EqualArrays(t, nodeSubjects(lines), []string{
		"chore: child dated before its parent",
		"chore: newest child",
	})
}

func TestTreeCommand_Reverse(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "a\n", "chore: Add A")
	temp_repo.CreateCommit(t, dir, "b.txt", "b\n", "chore: Add B")
	temp_repo.CreateCommit(t, dir, "c.txt", "c\n", "chore: Add C")
	repo := git.Repo{Dir: dir}

	var buf bytes.Buffer
	cmd := &TreeCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}, Reverse: true}
	err := cmd.Execute(nil)
	require.NoError(t, err)

	out := buf.String()
	idxA := strings.Index(out, "chore: Add A")
	idxB := strings.Index(out, "chore: Add B")
	idxC := strings.Index(out, "chore: Add C")
	assert.That(t, idxA >= 0 && idxB >= 0 && idxC >= 0, "all commits should appear")
	assert.That(t, idxC < idxB, "with --reverse, newest (Add C) should come before older (Add B)")
	assert.That(t, idxB < idxA, "with --reverse, Add B should come before Add A")
}

func TestHandleWatchWheel(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		buttons  tcell.ButtonMask
		scrolled bool
		off      int
	}{
		{"up", tcell.WheelUp, true, 7},
		{"down", tcell.WheelDown, true, 13},
		{"click", tcell.Button1, false, 10},
		{"release", tcell.ButtonNone, false, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			off, tail := 10, true
			ev := tcell.NewEventMouse(3, 4, tc.buttons, tcell.ModNone)
			assert.Equal(t, handleWatchWheel(ev, &off, &tail), tc.scrolled)
			assert.Equal(t, off, tc.off)
			assert.Equal(t, tail, !tc.scrolled)
		})
	}
}

// Regression: the parts of a joined emoji in a file name or a commit message
// each took their own columns, which pushed the rest of the line off.
func TestRegressionWatchLinesKeepClustersWhole(t *testing.T) {
	const astronaut = "\U0001F469\u200d\U0001F680"
	var out bytes.Buffer
	scr, err := litescreen.NewWithOptions(litescreen.Options{Out: &out, Size: func() (int, int) { return 6, 3 }})
	assert.NoError(t, err)
	assert.NoError(t, scr.Init())
	defer scr.Fini()

	writePlain(scr, 0, 0, "a"+astronaut+"b", tcell.StyleDefault, 6, 3)
	writeAnsi(scr, 0, 1, "\x1b[1ma"+astronaut+"b", tcell.StyleDefault, 6, 3)
	drawTruncIndicator(scr, 2, []string{"ab" + astronaut + "cd"}, 6, 3) // just fits
	out.Reset()
	scr.Show()
	for _, row := range []string{"1", "2"} {
		assert.ContainsString(t, out.String(), "\x1b["+row+";2H"+astronaut)
		assert.ContainsString(t, out.String(), "\x1b["+row+";4Hb")
	}
	assert.That(t, !strings.Contains(out.String(), ">"), "the line fits: %q", out.String())
}
