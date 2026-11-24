package commands

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
	"github.com/lczyk/gitgum/src/graph"
)

func TestFormatLabel_Plain(t *testing.T) {
	cases := map[string]struct {
		decos   []string
		subject string
		want    string
	}{
		"bare":             {nil, "feat: x", "abc1234 feat: x"},
		"empty subject":    {nil, "", "abc1234"},
		"refs, no subject": {[]string{"refs/heads/main"}, "", "abc1234 (main)"},
		"attached head": {
			[]string{"HEAD -> refs/heads/main", "tag: refs/tags/v1", "refs/remotes/origin/main"},
			"feat: x",
			"abc1234 (HEAD -> main, tag: v1, origin/main) feat: x",
		},
		"detached head":          {[]string{"HEAD", "refs/heads/main"}, "feat: x", "abc1234 (HEAD, main) feat: x"},
		"slashes survive":        {[]string{"refs/heads/feat/x", "refs/remotes/origin/feat/x"}, "s", "abc1234 (feat/x, origin/feat/x) s"},
		"other namespaces whole": {[]string{"refs/stash", "refs/notes/commits", "grafted"}, "s", "abc1234 (refs/stash, refs/notes/commits, grafted) s"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, formatLabel("abc1234", tc.decos, tc.subject, false), tc.want)
		})
	}
}

func TestFormatLabel_Color(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1") // colorCommitSubject consults the environment itself
	const (
		hash  = ansiYellow + "abc1234" + ansiReset
		open  = ansiBoldYellow + "(" + ansiReset
		sep   = ansiBoldYellow + ", " + ansiReset
		close = ansiBoldYellow + ")" + ansiReset
	)
	cases := map[string]struct {
		decos   []string
		subject string
		want    string
	}{
		"each namespace has its colour": {
			[]string{"HEAD -> refs/heads/feat/x", "tag: refs/tags/v1", "refs/remotes/origin/main", "refs/stash", "grafted"},
			"plain subject",
			hash + " " + open +
				ansiBoldCyan + "HEAD" + ansiReset + ansiBoldYellow + " -> " + ansiReset +
				// a local branch with a slash in it is still a local branch
				ansiBoldGreen + "feat/x" + ansiReset + sep +
				ansiBoldYellow + "tag: v1" + ansiReset + sep +
				ansiBoldRed + "origin/main" + ansiReset + sep +
				ansiBoldMagenta + "refs/stash" + ansiReset + sep +
				"grafted" +
				close + " plain subject",
		},
		"detached head": {
			[]string{"HEAD"}, "",
			hash + " " + open + ansiBoldCyan + "HEAD" + ansiReset + close,
		},
		"subject in parens is not painted as refs": {
			nil, "(HEAD -> main) x",
			hash + " (HEAD -> main) x",
		},
		// The tag names reach the subject painter: text after "release: " that
		// matches a tag on the same commit is painted too, and only then.
		"release subject matching a tag on the commit": {
			[]string{"tag: refs/tags/v1.2.3"}, "release: v1.2.3",
			hash + " " + open + ansiBoldYellow + "tag: v1.2.3" + ansiReset + close + " " +
				ansiBoldYellow + "release" + ansiReset + ansiBoldYellow + ": " + ansiReset +
				ansiBoldYellow + "v1.2.3" + ansiReset,
		},
		"release subject with no matching tag": {
			[]string{"tag: refs/tags/v9"}, "release: v1.2.3",
			hash + " " + open + ansiBoldYellow + "tag: v9" + ansiReset + close + " " +
				ansiBoldYellow + "release" + ansiReset + ansiBoldYellow + ": " + ansiReset + "v1.2.3",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, formatLabel("abc1234", tc.decos, tc.subject, true), tc.want)
		})
	}
}

func TestParseNativeCommits(t *testing.T) {
	raw := strings.Join([]string{
		"aaa bbb ccc\x001700000300\x00a1\x00HEAD -> refs/heads/main, tag: refs/tags/v1\x00merge: two parents",
		"bbb ddd\x001700000200\x00b1\x00\x00fix (HEAD) in the subject",
		"ddd \x001700000100\x00d1\x00HEAD\x00",
		"", // blank lines and short lines are not commits
		"eee \x001700000000\x00e1",
	}, "\n")

	got := parseNativeCommits(raw, false, true)
	want := []graph.Node{
		{ID: "aaa", Label: "a1 (HEAD -> main, tag: v1) merge: two parents", Parents: []string{"bbb", "ccc"}, Epoch: 1700000300, Float: true},
		// HEAD in a subject is not a decoration.
		{ID: "bbb", Label: "b1 fix (HEAD) in the subject", Parents: []string{"ddd"}, Epoch: 1700000200},
		{ID: "ddd", Label: "d1 (HEAD)", Parents: []string{}, Epoch: 1700000100, Float: true},
	}
	require.Equal(t, len(got), len(want))
	for i := range want {
		assert.Equal(t, got[i].ID, want[i].ID)
		assert.Equal(t, got[i].Label, want[i].Label)
		assert.EqualArrays(t, got[i].Parents, want[i].Parents)
		assert.Equal(t, got[i].Epoch, want[i].Epoch)
		assert.Equal(t, got[i].Float, want[i].Float, "float of %s", want[i].ID)
	}

	for _, n := range parseNativeCommits(raw, false, false) {
		assert.That(t, !n.Float, "%s floats with floatHead off", n.ID)
	}
}

func TestNodeIDs(t *testing.T) {
	// A hash in a parent field is not a node of the window. A root still has
	// the separator space of "%H %P" after its hash.
	raw := "aaa bbb\x001\x00a1\x00\x00s\n\nccc \x002\x00c1\x00\x00s\n"
	assert.EqualArrays(t, nodeIDs(raw), []string{"aaa", "ccc"})
	assert.Equal(t, len(nodeIDs("")), 0)
}

var shortHashRe = regexp.MustCompile(`[0-9a-f]{7,} `)

// treeLines runs the tree command and returns its output lines with the
// abbreviated hashes dropped, so they can be compared exactly.
func treeLines(t *testing.T, cmd *TreeCommand) []string {
	t.Helper()
	var buf bytes.Buffer
	cmd.Out = &buf
	require.NoError(t, cmd.Execute(nil))
	out := strings.TrimRight(buf.String(), "\n")
	if out == "" {
		return nil
	}
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		lines[i] = shortHashRe.ReplaceAllString(l, "")
	}
	return lines
}

// decorationRepo has, on the commit below HEAD, one ref from each namespace
// the label shortens and a subject that opens with a parenthesis.
func decorationRepo(t *testing.T) git.Repo {
	t.Helper()
	dir := temp_repo.NewRepo(t)
	temp_repo.CreateCommit(t, dir, "a.txt", "a\n", "(wip) parens first")
	temp_repo.RunGit(t, dir, "branch", "feat/x")
	temp_repo.RunGit(t, dir, "tag", "v1")
	temp_repo.RunGit(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
	temp_repo.CreateCommit(t, dir, "b.txt", "b\n", "(wip) no refs here")
	temp_repo.CreateCommit(t, dir, "c.txt", "c\n", "feat: c")
	return git.Repo{Dir: dir}
}

func TestTreeCommand_Decorations(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("FORCE_COLOR", "")
	lines := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: decorationRepo(t)}})
	require.Equal(t, len(lines), 4)
	assert.Equal(t, lines[0], "* chore: init")
	// git picks the order inside the parens, so check membership.
	refs, subject, ok := strings.Cut(strings.TrimPrefix(lines[1], "* ("), ") ")
	require.That(t, ok, "no decoration group in %q", lines[1])
	got := strings.Split(refs, ", ")
	assert.Equal(t, len(got), 3)
	for _, want := range []string{"tag: v1", "origin/main", "feat/x"} {
		assert.That(t, strings.Contains(", "+refs+", ", ", "+want+", "), "%q missing from %q", want, refs)
	}
	assert.Equal(t, subject, "(wip) parens first")
	assert.Equal(t, lines[2], "* (wip) no refs here")
	assert.Equal(t, lines[3], "* (HEAD -> main) feat: c")
}

func TestTreeCommand_DecorationColors(t *testing.T) {
	t.Setenv("FORCE_COLOR", "1")
	var buf bytes.Buffer
	cmd := &TreeCommand{cmdIO: cmdIO{Out: &buf, Repo: decorationRepo(t)}}
	require.NoError(t, cmd.Execute(nil))
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	require.Equal(t, len(lines), 4)

	assert.ContainsString(t, lines[1], ansiBoldGreen+"feat/x"+ansiReset, "a local branch with a slash is a local branch")
	assert.ContainsString(t, lines[1], ansiBoldRed+"origin/main"+ansiReset)
	assert.ContainsString(t, lines[1], ansiBoldYellow+"tag: v1"+ansiReset)
	assert.That(t, strings.HasSuffix(lines[1], ansiBoldYellow+")"+ansiReset+" (wip) parens first"), "subject painted: %q", lines[1])
	// No decoration: the parens in the subject stay plain text after the hash.
	assert.That(t, strings.HasSuffix(lines[2], ansiReset+" (wip) no refs here"), "subject painted as refs: %q", lines[2])
	assert.That(t, !strings.Contains(lines[2], ansiBoldYellow), "subject painted as refs: %q", lines[2])
	assert.ContainsString(t, lines[3], ansiBoldCyan+"HEAD"+ansiReset+ansiBoldYellow+" -> "+ansiReset+ansiBoldGreen+"main"+ansiReset)
}

// Three tips, the checked-out one the oldest. A newer branch has "(HEAD)" in
// the subject of a commit below its tip -- below, because only an undecorated
// commit can have its subject mistaken for a decoration.
func headFloatRepo(t *testing.T) git.Repo {
	t.Helper()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "checkout", "-b", "old")
	backdatedCommit(t, dir, "chore: checked out", "2020-06-01T12:00:00+0000")
	temp_repo.RunGit(t, dir, "checkout", "-b", "decoy", "main")
	backdatedCommit(t, dir, "fix (HEAD) decoy", "2020-06-02T12:00:00+0000")
	backdatedCommit(t, dir, "chore: decoy tip", "2020-06-02T13:00:00+0000")
	temp_repo.RunGit(t, dir, "checkout", "-b", "new", "main")
	backdatedCommit(t, dir, "chore: newest", "2020-06-03T12:00:00+0000")
	temp_repo.RunGit(t, dir, "checkout", "old")
	return git.Repo{Dir: dir}
}

func lastLabel(lines []string) string {
	for i := len(lines) - 1; i >= 0; i-- {
		if _, label, ok := strings.Cut(lines[i], "* "); ok {
			return strings.TrimLeft(label, "| ")
		}
	}
	return ""
}

func TestTreeCommand_HeadFloat(t *testing.T) {
	repo := headFloatRepo(t)

	t.Run("checked-out commit sinks below newer tips", func(t *testing.T) {
		lines := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: repo}, All: true})
		assert.Equal(t, lastLabel(lines), "(HEAD -> old) chore: checked out")
	})

	t.Run("off: the newest tip takes the bottom row", func(t *testing.T) {
		lines := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: repo}, All: true, NoHeadFloat: true})
		assert.Equal(t, lastLabel(lines), "(new) chore: newest")
	})

	t.Run("reverse puts it on top instead", func(t *testing.T) {
		lines := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: repo}, All: true, Reverse: true})
		require.That(t, len(lines) > 0, "no output")
		assert.Equal(t, lines[0], "* (HEAD -> old) chore: checked out")
	})
}

// HEAD detached below the --since window: head-float splices it back in along
// with the commits linking it to the window, so the graph stays connected.
func TestTreeCommand_HeadFloatBridgesToWindow(t *testing.T) {
	dir := temp_repo.NewRepo(t)
	backdatedCommit(t, dir, "chore: detached here", "2020-01-01T12:00:00+0000")
	temp_repo.RunGit(t, dir, "tag", "anchor")
	backdatedCommit(t, dir, "chore: bridge", "2020-02-01T12:00:00+0000")
	backdatedCommit(t, dir, "chore: in window", "2020-06-20T10:00:00+0000")
	backdatedCommit(t, dir, "chore: tip", "2020-06-20T12:00:00+0000")
	temp_repo.RunGit(t, dir, "checkout", "--detach", "anchor")
	repo := git.Repo{Dir: dir}

	t.Run("spliced", func(t *testing.T) {
		lines := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: repo}, Since: "3h"})
		assert.EqualArrays(t, lines, []string{
			"* (HEAD, tag: anchor) chore: detached here",
			"* chore: bridge",
			"* chore: in window",
			"* (main) chore: tip",
		})
	})

	t.Run("off: the window alone", func(t *testing.T) {
		lines := treeLines(t, &TreeCommand{cmdIO: cmdIO{Repo: repo}, Since: "3h", NoHeadFloat: true})
		assert.EqualArrays(t, lines, []string{
			"* chore: in window",
			"* (main) chore: tip",
		})
	})
}
