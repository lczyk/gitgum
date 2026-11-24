package commands

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
)

func TestParseSinceArg(t *testing.T) {
	cases := map[string]struct {
		in       string
		wantDur  time.Duration
		wantDate string
		wantN    int
		wantErr  bool
	}{
		"empty":       {"", 0, "", 0, false},
		"shorthand w": {"2w", 2 * 7 * 24 * time.Hour, "", 0, false},
		"shorthand d": {"10d", 10 * 24 * time.Hour, "", 0, false},
		"shorthand h": {"1h", time.Hour, "", 0, false},
		"shorthand m": {"30m", 30 * time.Minute, "", 0, false},
		"shorthand s": {"45s", 45 * time.Second, "", 0, false},
		"shorthand y": {"3y", 3 * 365 * 24 * time.Hour, "", 0, false},
		"iso date":    {"2024-01-01", 0, "2024-01-01", 0, false},
		"iso datetime": {
			"2024-01-01T12:00:00", 0, "2024-01-01T12:00:00", 0, false,
		},
		"depth":            {"4", 0, "", 4, false},
		"zero depth":       {"0", 0, "", 0, true},
		"negative depth":   {"-1", 0, "", 0, true},
		"unknown unit":     {"2x", 0, "", 0, true},
		"junk":             {"yesterday", 0, "", 0, true},
		"two weeks ago":    {"2 weeks ago", 0, "", 0, true},
		"approxidate fail": {"2.weeks.ago", 0, "", 0, true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			gotDur, gotDate, gotN, err := parseSinceArg(tc.in)
			if tc.wantErr {
				assert.That(t, err != nil, "expected error for %q", tc.in)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, gotDur, tc.wantDur)
			assert.Equal(t, gotDate, tc.wantDate)
			assert.Equal(t, gotN, tc.wantN)
		})
	}
}

func TestHandleFollowKey(t *testing.T) {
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
			alive := handleFollowKey(tc.ev, &off, &tail, screenH)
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
func TestHandleFollowKey_TinyScreen(t *testing.T) {
	off := 0
	tail := false
	handleFollowKey(tcell.NewEventKey(tcell.KeyPgDn, 0, tcell.ModNone), &off, &tail, 1)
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

	t.Run("empty since shows full history across all branches", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		cmd := &TreeCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}}
		err := cmd.Execute(nil)
		require.NoError(t, err)

		out := buf.String()
		assert.ContainsString(t, out, "*", "should contain graph node markers")
		assert.ContainsString(t, out, "chore: Add A")
		assert.ContainsString(t, out, "chore: Add B on feature")
		assert.ContainsString(t, out, "chore: Add C on main")
		assert.ContainsString(t, out, "main")
		assert.ContainsString(t, out, "feature")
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

	t.Run("ancient since shows full history", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		cmd := &TreeCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}, Since: "2000-01-01"}
		err := cmd.Execute(nil)
		require.NoError(t, err)

		out := buf.String()
		assert.ContainsString(t, out, "chore: Add A")
		assert.ContainsString(t, out, "chore: Add B on feature")
		assert.ContainsString(t, out, "chore: Add C on main")
	})

	t.Run("future iso since keeps only HEAD via head-float", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		cmd := &TreeCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}, Since: "2099-01-01"}
		err := cmd.Execute(nil)
		require.NoError(t, err)

		out := strings.TrimSpace(buf.String())
		// Head-float always keeps the checked-out commit in view, even when the
		// --since window would otherwise filter everything out. HEAD here is the
		// main tip ("Add C on main"); the rest stay hidden.
		assert.ContainsString(t, out, "chore: Add C on main")
		assert.That(t, !strings.Contains(out, "chore: Add A"), "non-HEAD commits stay filtered")
		assert.That(t, !strings.Contains(out, "chore: Add B on feature"), "non-HEAD commits stay filtered")
	})

	t.Run("future iso since with --no-head-float shows nothing", func(t *testing.T) {
		t.Parallel()
		var buf bytes.Buffer
		cmd := &TreeCommand{cmdIO: cmdIO{Out: &buf, Repo: repo}, Since: "2099-01-01", NoHeadFloat: true}
		err := cmd.Execute(nil)
		require.NoError(t, err)

		out := strings.TrimSpace(buf.String())
		assert.Equal(t, out, "")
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

func TestTreeCommand_SinceRelativeToNewestCommit(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	// Backdated to 2020: a wall-clock-relative "2w" would show none of this.
	// The window hangs off the newest commit on any branch, not off HEAD --
	// "side" runs three weeks ahead of the checked-out tip, which leaves
	// HEAD's own commit outside a 2w window.
	backdatedCommit(t, dir, "chore: head", "2020-06-01T12:00:00+0000")
	temp_repo.RunGit(t, dir, "checkout", "-b", "side")
	backdatedCommit(t, dir, "chore: side old", "2020-06-15T12:00:00+0000")
	backdatedCommit(t, dir, "chore: side new", "2020-06-22T12:00:00+0000")
	temp_repo.RunGit(t, dir, "checkout", "main")

	lines := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: git.Repo{Dir: dir}}, Since: "2w", NoHeadFloat: true})
	assert.EqualArrays(t, lines, []string{
		"* chore: side old",
		"* (side) chore: side new",
	})
}

// --all is spelled as an alias for an empty --since, so it has to beat the
// flag's "2w" default rather than be narrowed by it.
func TestTreeCommand_AllOverridesSince(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	backdatedCommit(t, dir, "chore: ancient", "2019-01-01T12:00:00+0000")
	backdatedCommit(t, dir, "chore: recent", "2020-06-20T12:00:00+0000")
	repo := git.Repo{Dir: dir}

	windowed := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: repo}, Since: "2w", NoHeadFloat: true})
	assert.EqualArrays(t, windowed, []string{"* (HEAD -> main) chore: recent"})

	all := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: repo}, Since: "2w", All: true, NoHeadFloat: true})
	assert.EqualArrays(t, all, []string{
		"* chore: init",
		"* chore: ancient",
		"* (HEAD -> main) chore: recent",
	})
}

// A shorthand --since is an absolute cutoff measured back from the newest
// commit, so the zone the process runs in must not move it. West of utc a
// zoneless cutoff lands after the newest commit and hides everything; east of
// it the window grows by the offset.
func TestTreeCommand_SinceShorthandIgnoresLocalZone(t *testing.T) {
	for _, zone := range []string{"UTC", "America/Los_Angeles", "Asia/Tokyo"} {
		t.Run(zone, func(t *testing.T) {
			t.Setenv("TZ", zone)
			dir := temp_repo.NewRepo(t)
			backdatedCommit(t, dir, "chore: outside", "2020-06-20T05:00:00+0000")
			backdatedCommit(t, dir, "chore: inside", "2020-06-20T10:00:00+0000")
			backdatedCommit(t, dir, "chore: newest", "2020-06-20T12:00:00+0000")

			var buf bytes.Buffer
			// No head-float: it would splice the newest commit back in and
			// mask an empty window.
			cmd := &TreeCommand{cmdIO: cmdIO{Out: &buf, Repo: git.Repo{Dir: dir}}, Since: "3h", NoHeadFloat: true}
			require.NoError(t, cmd.Execute(nil))

			out := buf.String()
			assert.ContainsString(t, out, "chore: newest")
			assert.ContainsString(t, out, "chore: inside")
			assert.That(t, !strings.Contains(out, "chore: outside"), "7h before the newest commit is outside a 3h window, got:\n%s", out)
		})
	}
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
