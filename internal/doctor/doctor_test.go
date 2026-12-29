package doctor

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/testutil/temp_repo"
)

// initRepoAt initialises a git repo at an explicit path (temp_repo's helpers
// pick their own random dir names; layout checks need controlled basenames).
func initRepoAt(t *testing.T, dir string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755), "mkdir")
	temp_repo.RunGit(t, dir, "init", "-b", "main")
	temp_repo.RunGit(t, dir, "config", "user.name", "Test User")
	temp_repo.RunGit(t, dir, "config", "user.email", "test@example.com")
	temp_repo.RunGit(t, dir, "config", "commit.gpgsign", "false")
	temp_repo.RunGit(t, dir, "config", "core.hooksPath", ".git/hooks")
	temp_repo.CreateCommit(t, dir, "README.md", "# test\n", "chore: init")
}

func TestMatchesRepoDir(t *testing.T) {
	t.Parallel()
	yes := []string{"foo", "foo-2", "foo-3", "foo-42"}
	no := []string{"foobar", "foo-", "foo-2a", "foo2", "bar", "foo-x", "-foo"}
	for _, s := range yes {
		assert.Equal(t, MatchesRepoDir(s, "foo"), true)
	}
	for _, s := range no {
		assert.Equal(t, MatchesRepoDir(s, "foo"), false)
	}
}

func TestRepoDirIndex(t *testing.T) {
	t.Parallel()
	cases := map[string]int{"foo": 1, "foo-2": 2, "foo-42": 42, "foo-02": 2}
	for base, want := range cases {
		n, ok := RepoDirIndex(base, "foo")
		assert.Equal(t, ok, true, base)
		assert.Equal(t, n, want, base)
	}
	for _, base := range []string{"foo-0", "foo-", "foo-1x", "foobar", "bar"} {
		_, ok := RepoDirIndex(base, "foo")
		assert.Equal(t, ok, false, base)
	}
}

func TestForgeRepoNames(t *testing.T) {
	t.Parallel()
	got := ForgeRepoNames([]string{
		"https://github.com/lczyk/gitgum",
		"git@gitlab.com:someone/gitgum.git",
		"https://github.com/other/fork",
		"git@example.com:team/x.git",
	})
	assert.Equal(t, len(got), 2)
	assert.Equal(t, got[0], "fork")
	assert.Equal(t, got[1], "gitgum")
}

func TestCheckRemoteNaming(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "origin", "https://github.com/lczyk/gitgum")
	temp_repo.RunGit(t, dir, "remote", "add", "nsklikas", "https://github.com/nsklikas/gitgum")
	temp_repo.RunGit(t, dir, "remote", "add", "custom", "git@example.com:team/gitgum.git")

	findings := checkRemoteNaming(newFacts(git.Repo{Dir: dir}))

	// origin -> fixable (should be "lczyk"); custom -> warning; nsklikas -> clean.
	var fixable, warning []Finding
	for _, f := range findings {
		if f.Severity == SevFixable {
			fixable = append(fixable, f)
		} else {
			warning = append(warning, f)
		}
	}
	require.Equal(t, len(fixable), 1, "one fixable (origin)")
	assert.ContainsString(t, fixable[0].Message, `remote "origin"`)
	assert.EqualArrays(t, fixable[0].Fixes, []string{"git remote rename origin lczyk"})

	require.Equal(t, len(warning), 1, "one warning (custom url)")
	assert.ContainsString(t, warning[0].Message, `remote "custom"`)
}

func TestCheckRemoteNaming_Clean(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "lczyk", "https://github.com/lczyk/gitgum")

	findings := checkRemoteNaming(newFacts(git.Repo{Dir: dir}))
	assert.Equal(t, len(findings), 0)
}

// twoTrackedRemotes has main track alice and feat track bob, at the given urls.
func twoTrackedRemotes(t *testing.T, aliceURL, bobURL string) string {
	t.Helper()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "checkout", "-b", "feat")
	temp_repo.RunGit(t, dir, "checkout", "main")
	// two remotes must exist for %(upstream:short) to resolve.
	temp_repo.RunGit(t, dir, "remote", "add", "alice", aliceURL)
	temp_repo.RunGit(t, dir, "remote", "add", "bob", bobURL)
	// point the two branches at different remotes via config directly.
	temp_repo.RunGit(t, dir, "config", "branch.main.remote", "alice")
	temp_repo.RunGit(t, dir, "config", "branch.main.merge", "refs/heads/main")
	temp_repo.RunGit(t, dir, "config", "branch.feat.remote", "bob")
	temp_repo.RunGit(t, dir, "config", "branch.feat.merge", "refs/heads/feat")
	return dir
}

func TestCheckUpstreams_DifferentRepos(t *testing.T) {
	t.Parallel()
	dir := twoTrackedRemotes(t, "https://github.com/alice/x", "https://github.com/bob/y")

	findings := checkUpstreams(newFacts(git.Repo{Dir: dir}))
	require.Equal(t, len(findings), 1, "different repos -> one warning")
	assert.Equal(t, findings[0].Severity, SevWarning)
	assert.ContainsString(t, findings[0].Message, "alice (x) <- main; bob (y) <- feat")
}

// The repo name alone decides, whatever the host: two remotes of one repo are
// the ordinary shared-repo-plus-personal-copy layout.
func TestCheckUpstreams_SameRepoAcrossRemotes(t *testing.T) {
	t.Parallel()
	dir := twoTrackedRemotes(t, "https://github.com/alice/x", "git@example.org:mirrors/x.git")

	findings := checkUpstreams(newFacts(git.Repo{Dir: dir}))
	assert.Equal(t, len(findings), 0)
}

func TestURLRepoName(t *testing.T) {
	t.Parallel()
	for url, want := range map[string]string{
		"https://github.com/alice/x":     "x",
		"https://github.com/alice/x.git": "x",
		"git@example.org:x.git":          "x",
		"/srv/git/x/":                    "x",
		"x":                              "x",
	} {
		assert.Equal(t, urlRepoName(url), want, url)
	}
}

func TestAbbreviate(t *testing.T) {
	t.Parallel()
	assert.Equal(t, abbreviate([]string{"b", "a"}, 3), "a, b")
	assert.Equal(t, abbreviate([]string{"d", "c", "b", "a"}, 3), "a, b, c, +1 more")
}

func TestCheckUpstreams_Consistent(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "alice", "https://github.com/alice/x")
	temp_repo.RunGit(t, dir, "config", "branch.main.remote", "alice")
	temp_repo.RunGit(t, dir, "config", "branch.main.merge", "refs/heads/main")

	findings := checkUpstreams(newFacts(git.Repo{Dir: dir}))
	assert.Equal(t, len(findings), 0)
}

func TestCheckLayout_StraySibling(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := filepath.Join(root, "gitgum")
	initRepoAt(t, repo)
	temp_repo.RunGit(t, repo, "remote", "add", "lczyk", "https://github.com/lczyk/gitgum")
	// a proper worktree sibling, and a stray dir that isn't one.
	temp_repo.RunGit(t, repo, "worktree", "add", filepath.Join(root, "gitgum-2"), "-b", "feat")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "gitgum-3"), 0o755), "mkdir stray")

	findings := checkLayout(newFacts(git.Repo{Dir: repo}))

	var adjacent []Finding
	for _, f := range findings {
		if f.Check == "adjacent-worktree" {
			adjacent = append(adjacent, f)
		}
	}
	require.Equal(t, len(adjacent), 1, "gitgum-3 flagged, gitgum-2 not")
	assert.ContainsString(t, adjacent[0].Message, "gitgum-3")
}

func TestCheckLayout_DirNaming(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := filepath.Join(root, "wrongname")
	initRepoAt(t, repo)
	temp_repo.RunGit(t, repo, "remote", "add", "lczyk", "https://github.com/lczyk/gitgum")

	findings := checkLayout(newFacts(git.Repo{Dir: repo}))

	var naming []Finding
	for _, f := range findings {
		if f.Check == "dir-naming" {
			naming = append(naming, f)
		}
	}
	require.Equal(t, len(naming), 1, "dir named wrongname flagged")
	assert.Equal(t, naming[0].Severity, SevFixable)
	assert.ContainsString(t, naming[0].Fixes[0], "gitgum")
}

// REGRESSION: the suggested mv didn't quote the paths, could move a worktree into
// a directory that has the name already, and left git with the old paths.
func TestCheckLayout_DirNamingFixWorks(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), `it's \\ here\`)
	repo := filepath.Join(root, "wrong name")
	require.NoError(t, os.MkdirAll(repo, 0o755))
	initRepoAt(t, repo)
	temp_repo.RunGit(t, repo, "remote", "add", "lczyk", "https://github.com/lczyk/gitgum")
	temp_repo.RunGit(t, repo, "worktree", "add", filepath.Join(root, "wrong too"), "-b", "feat")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "gitgum-2"), 0o755))

	var fixes []string
	for _, f := range checkLayout(newFacts(git.Repo{Dir: repo})) {
		if f.Check == "dir-naming" {
			fixes = append(fixes, f.Fixes...)
		}
	}
	// one shell, whose working directory moves along with the repo
	cmd := exec.Command("sh", "-ec", strings.Join(fixes, "\n"))
	cmd.Dir = repo
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%q: %s", fixes, out)
	for _, dir := range []string{"gitgum", "gitgum-3"} {
		temp_repo.RunGit(t, filepath.Join(root, dir), "status")
	}
	assert.Equal(t, shellQuote(`a'b\`), `'a'"'"'b'\\''`, "fish takes a backslash in quotes as an escape")
	left, err := os.ReadDir(filepath.Join(root, "gitgum-2"))
	require.NoError(t, err)
	assert.Len(t, left, 0)
}

func TestCheckLayout_CleanNoGithubRemote(t *testing.T) {
	t.Parallel()
	// no github remote -> can't derive repo name -> no dir/adjacent findings.
	root := t.TempDir()
	repo := filepath.Join(root, "whatever")
	initRepoAt(t, repo)

	findings := checkLayout(newFacts(git.Repo{Dir: repo}))
	assert.Equal(t, len(findings), 0)
}

func TestCheckPRBranchNaming_SingleRemoteFixable(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "origin", "https://github.com/lczyk/gitgum")
	temp_repo.RunGit(t, dir, "branch", "pr-51")

	findings := checkPRBranchNaming(newFacts(git.Repo{Dir: dir}))
	require.Equal(t, len(findings), 1, "one old pr-N branch")
	assert.Equal(t, findings[0].Check, "pr-branch-naming")
	assert.Equal(t, findings[0].Severity, SevFixable)
	assert.EqualArrays(t, findings[0].Fixes, []string{"git branch -m pr-51 pr/origin/51"})
}

func TestCheckPRBranchNaming_AmbiguousRemoteWarns(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "a", "https://github.com/a/x")
	temp_repo.RunGit(t, dir, "remote", "add", "b", "https://github.com/b/x")
	temp_repo.RunGit(t, dir, "branch", "pr-7")

	findings := checkPRBranchNaming(newFacts(git.Repo{Dir: dir}))
	require.Equal(t, len(findings), 1, "one old pr-N branch")
	assert.Equal(t, findings[0].Severity, SevWarning)
	assert.Len(t, findings[0].Fixes, 0)
}

func TestCheckPRBranchNaming_NewSchemeIgnored(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "origin", "https://github.com/lczyk/gitgum")
	temp_repo.RunGit(t, dir, "branch", "pr/origin/9")
	temp_repo.RunGit(t, dir, "branch", "prancing") // not a PR branch

	assert.Equal(t, len(checkPRBranchNaming(newFacts(git.Repo{Dir: dir}))), 0)
}

func TestCheckPrunableWorktrees(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := filepath.Join(root, "gitgum")
	initRepoAt(t, repo)
	wtPath := filepath.Join(root, "gitgum-2")
	temp_repo.RunGit(t, repo, "worktree", "add", wtPath, "-b", "feat")
	require.NoError(t, os.RemoveAll(wtPath), "remove worktree dir out from under git")

	findings := checkPrunableWorktrees(newFacts(git.Repo{Dir: repo}))
	require.Equal(t, len(findings), 1, "the removed worktree is prunable")
	assert.Equal(t, findings[0].Check, "prunable-worktree")
	assert.Equal(t, findings[0].Severity, SevFixable)
	assert.EqualArrays(t, findings[0].Fixes, []string{"git worktree prune"})
}

func TestCheckGoneUpstreams(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "origin", "https://github.com/x/y")
	// upstream configured, but refs/remotes/origin/main was never fetched -> gone.
	temp_repo.RunGit(t, dir, "config", "branch.main.remote", "origin")
	temp_repo.RunGit(t, dir, "config", "branch.main.merge", "refs/heads/main")

	findings := checkGoneUpstreams(newFacts(git.Repo{Dir: dir}))
	require.Equal(t, len(findings), 1, "main's upstream is gone")
	assert.Equal(t, findings[0].Check, "gone-upstream")
	assert.Equal(t, findings[0].Severity, SevWarning)
	assert.ContainsString(t, findings[0].Message, "main")
	assert.EqualArrays(t, findings[0].Fixes, []string{"git branch --unset-upstream main", "git branch -d main"})
}

func TestCheckDuplicateRemotes(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "origin", "https://github.com/lczyk/gitgum")
	temp_repo.RunGit(t, dir, "remote", "add", "dup", "https://github.com/lczyk/gitgum")

	findings := checkDuplicateRemotes(newFacts(git.Repo{Dir: dir}))
	require.Equal(t, len(findings), 1, "origin and dup share a url")
	assert.Equal(t, findings[0].Severity, SevWarning)
	assert.ContainsString(t, findings[0].Message, "dup")
	assert.ContainsString(t, findings[0].Message, "origin")
}

// Diagnose aggregates findings from every check. A repo in a correctly-named
// dir with a correctly-named remote is clean.
func TestDiagnose_CleanRepo(t *testing.T) {
	t.Parallel()
	repo := filepath.Join(t.TempDir(), "gitgum")
	initRepoAt(t, repo)
	temp_repo.RunGit(t, repo, "remote", "add", "lczyk", "https://github.com/lczyk/gitgum")
	assert.Equal(t, len(Diagnose(git.Repo{Dir: repo})), 0)
}

func TestDiagnose_MisnamedRemote(t *testing.T) {
	t.Parallel()
	repo := filepath.Join(t.TempDir(), "gitgum")
	initRepoAt(t, repo)
	temp_repo.RunGit(t, repo, "remote", "add", "origin", "https://github.com/lczyk/gitgum")

	findings := Diagnose(git.Repo{Dir: repo})
	require.Equal(t, len(findings), 1, "only remote-naming fires (dir + repo are named gitgum)")
	assert.Equal(t, findings[0].Check, "remote-naming")
	assert.Equal(t, findings[0].Severity, SevFixable)
}

func findingsFor(findings []Finding, check string) map[string]Finding {
	out := map[string]Finding{}
	for _, f := range findings {
		if f.Check == check {
			for _, word := range []string{"pushed", "multi", "cut", "cutfork", "stack", "own", "plain"} {
				if strings.Contains(f.Message, `"`+word+`"`) {
					out[word] = f
				}
			}
		}
	}
	return out
}

// namesakeRepo builds one branch per namesake case, tracking origin unless
// noted, with fork as a second remote:
//   - pushed: pushed to origin without -u.
//   - multi: pushed to origin and fork without -u.
//   - plain: never pushed.
//   - cut: tracks origin/main, and pushed to origin as itself.
//   - cutfork: tracks origin/main, pushed only to fork.
//   - own: tracks its own origin namesake.
//   - stack: tracks the local main, and pushed to origin as itself.
func namesakeRepo(t *testing.T) string {
	t.Helper()
	local, _ := temp_repo.NewRepoWithRemote(t)
	forkBare := t.TempDir()
	temp_repo.RunGit(t, forkBare, "init", "--bare")
	temp_repo.RunGit(t, local, "remote", "add", "fork", forkBare)
	temp_repo.RunGit(t, local, "fetch", "origin")

	for _, b := range []string{"pushed", "multi", "plain", "stack"} {
		temp_repo.RunGit(t, local, "branch", b)
	}
	temp_repo.RunGit(t, local, "branch", "--track", "cut", "origin/main")
	temp_repo.RunGit(t, local, "branch", "--track", "cutfork", "origin/main")
	temp_repo.RunGit(t, local, "branch", "own")
	temp_repo.RunGit(t, local, "branch", "--set-upstream-to=main", "stack")

	temp_repo.RunGit(t, local, "push", "origin", "pushed", "multi", "cut", "stack")
	temp_repo.RunGit(t, local, "push", "-u", "origin", "own")
	temp_repo.RunGit(t, local, "push", "fork", "multi", "cutfork")
	return local
}

func TestCheckUntrackedNamesakes(t *testing.T) {
	t.Parallel()
	got := findingsFor(checkUntrackedNamesakes(newFacts(git.Repo{Dir: namesakeRepo(t)})), "untracked-namesake")

	assert.Equal(t, len(got), 2, got)
	pushed := got["pushed"]
	assert.Equal(t, pushed.Severity, SevFixable)
	assert.EqualArrays(t, pushed.Fixes, []string{"git branch --set-upstream-to=origin/pushed pushed"})

	multi := got["multi"]
	assert.Equal(t, multi.Severity, SevWarning)
	assert.EqualArrays(t, multi.Fixes, []string{
		"git branch --set-upstream-to=fork/multi multi",
		"git branch --set-upstream-to=origin/multi multi",
	})
}

func TestCheckMismatchedUpstreams(t *testing.T) {
	t.Parallel()
	got := findingsFor(checkMismatchedUpstreams(newFacts(git.Repo{Dir: namesakeRepo(t)})), "mismatched-upstream")

	assert.Equal(t, len(got), 2, got)
	cut := got["cut"]
	assert.Equal(t, cut.Severity, SevWarning)
	assert.ContainsString(t, cut.Message, "tracks origin/main")
	assert.EqualArrays(t, cut.Fixes, []string{"git branch --set-upstream-to=origin/cut cut"})

	// no namesake on the tracked remote: the other remote's is offered.
	assert.EqualArrays(t, got["cutfork"].Fixes, []string{"git branch --set-upstream-to=fork/cutfork cutfork"})
}

// A remote-branch listing that fails is reported once, not by both checks.
func TestCheckNamesakes_RemoteBranchesError(t *testing.T) {
	t.Parallel()
	f := &facts{remoteBranchesErr: os.ErrPermission}
	assert.Equal(t, len(checkUntrackedNamesakes(f)), 1)
	assert.Equal(t, len(checkMismatchedUpstreams(f)), 0)
}

// REGRESSION: branch names weren't quoted, so the shell could read a semicolon in one
// as the end of the command.
func TestFixes_QuoteBranchNames(t *testing.T) {
	t.Parallel()
	dir := temp_repo.NewRepo(t)
	temp_repo.RunGit(t, dir, "remote", "add", "origin", "https://github.com/x/y")
	temp_repo.RunGit(t, dir, "branch", "a;b")
	temp_repo.RunGit(t, dir, "config", "branch.a;b.remote", "origin")
	temp_repo.RunGit(t, dir, "config", "branch.a;b.merge", "refs/heads/a;b")
	findings := checkGoneUpstreams(newFacts(git.Repo{Dir: dir}))
	require.Len(t, findings, 1)
	assert.EqualArrays(t, findings[0].Fixes, []string{"git branch --unset-upstream 'a;b'", "git branch -d 'a;b'"})
	assert.Equal(t, setUpstreamFix("origin", "a;b"), "git branch --set-upstream-to='origin/a;b' 'a;b'")
}
