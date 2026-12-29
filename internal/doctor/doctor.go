// Package doctor holds gg's repo-health rules and the engine that runs them.
// It is presentation-free: Diagnose returns findings, and callers (the `doctor`
// command, gg clone's dir-naming check) decide how to surface them. Keeping it
// its own package gives a hard boundary -- nothing here depends on the command
// layer.
package doctor

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/pr"
)

// Severity classifies a doctor finding.
//
//   - Fixable: a known, deterministic inconsistency with a suggested remediation
//     (e.g. a misnamed github remote). doctor prints the fix; it does not run it.
//   - Warning: something doctor can't reason about (custom remote url, divergent
//     upstreams). informational only; never blocks gg. may still suggest fixes,
//     as alternatives for the user to pick between.
type Severity int

const (
	SevFixable Severity = iota
	SevWarning
)

// Finding is a single issue reported by a check.
type Finding struct {
	Check    string   // check id, e.g. "remote-naming"
	Severity Severity // Fixable | Warning
	Message  string   // human description of what's wrong
	Fixes    []string // suggested remediation commands
}

// facts is the git state the checks read, taken once per run and shared.
// Three answers -- the remotes and their urls, the local branches, the
// worktrees -- are each wanted by several checks, and the errors travel with
// them: the checks disagree about what a failed read means, one reporting it
// where another stays quiet because a sibling already will.
//
// Every field is populated before any check runs, so a check reads plain data.
type facts struct {
	remotes    []string
	remotesErr error
	// urls is keyed by remote name and holds an entry for every name in
	// remotes, so a check iterating remotes always finds one.
	urls    map[string]string
	urlErrs map[string]error

	branches    []git.LocalBranch
	branchesErr error

	// remoteBranches is the remote-tracking refs, keyed by remote.
	remoteBranches    map[string][]string
	remoteBranchesErr error

	worktrees    []git.Worktree
	worktreesErr error
}

// newFacts takes every read the checks need, overlapping the independent ones.
// The urls come second because there is nothing to read a url for until the
// remotes are named.
func newFacts(r git.Repo) *facts {
	f := &facts{urls: map[string]string{}, urlErrs: map[string]error{}}

	var wg sync.WaitGroup
	wg.Add(4)
	go func() { defer wg.Done(); f.remotes, f.remotesErr = r.GetRemotes() }()
	go func() { defer wg.Done(); f.branches, f.branchesErr = r.LocalBranches() }()
	go func() { defer wg.Done(); f.remoteBranches, f.remoteBranchesErr = r.RemoteBranches() }()
	go func() { defer wg.Done(); f.worktrees, f.worktreesErr = r.Worktrees() }()
	wg.Wait()

	urls := make([]string, len(f.remotes))
	errs := make([]error, len(f.remotes))
	wg.Add(len(f.remotes))
	for i, name := range f.remotes {
		go func() {
			defer wg.Done()
			urls[i], errs[i] = r.RemoteURL(name)
		}()
	}
	wg.Wait()
	for i, name := range f.remotes {
		f.urls[name], f.urlErrs[name] = urls[i], errs[i]
	}
	return f
}

// remoteURL is the url read for one of the remotes in f.remotes.
func (f *facts) remoteURL(name string) (string, error) {
	return f.urls[name], f.urlErrs[name]
}

// doctorChecks is the ordered set of diagnostics doctor runs. Each returns its
// findings; internal git errors surface as warnings rather than aborting the run.
var doctorChecks = []func(*facts) []Finding{
	checkRemoteNaming,
	checkUpstreams,
	checkLayout,
	checkPRBranchNaming,
	checkPrunableWorktrees,
	checkGoneUpstreams,
	checkUntrackedNamesakes,
	checkMismatchedUpstreams,
	checkDuplicateRemotes,
	checkReservedRemoteNames,
}

// Diagnose runs every doctor check against r and returns the combined findings
// in discovery order (unsorted -- presentation decides ordering).
func Diagnose(r git.Repo) []Finding {
	f := newFacts(r)
	var findings []Finding
	for _, check := range doctorChecks {
		findings = append(findings, check(f)...)
	}
	return findings
}

// checkRemoteNaming enforces gg's opinion that a remote on a known forge is
// named after its user/org -- the USER in github.com/USER/REPO -- not "origin".
// Urls on an unmodelled forge (or unparseable ones) can't be judged, so they
// surface as warnings rather than violations.
func checkRemoteNaming(f *facts) []Finding {
	if f.remotesErr != nil {
		return []Finding{{Check: "remote-naming", Severity: SevWarning,
			Message: fmt.Sprintf("could not list remotes: %v", f.remotesErr)}}
	}
	var out []Finding
	for _, name := range f.remotes {
		url, err := f.remoteURL(name)
		if err != nil {
			out = append(out, Finding{Check: "remote-naming", Severity: SevWarning,
				Message: fmt.Sprintf("could not read url for remote %q: %v", name, err)})
			continue
		}
		ref, ok := git.ParseRepoRef(url)
		if !ok || ref.Forge == git.ForgeUnknown {
			out = append(out, Finding{Check: "remote-naming", Severity: SevWarning,
				Message: fmt.Sprintf("remote %q has an unrecognised url %q; cannot verify its name", name, url)})
			continue
		}
		if name != ref.Owner() {
			out = append(out, Finding{Check: "remote-naming", Severity: SevFixable,
				Message: fmt.Sprintf("remote %q points at %s user %q but is not named after it", name, ref.Forge, ref.Owner()),
				Fixes:   []string{fmt.Sprintf("git remote rename %s %s", shellQuote(name), shellQuote(ref.Owner()))}})
		}
	}
	return out
}

// checkUpstreams warns when local branches track remotes that hold different
// repos. Tracking several remotes of one repo is fine -- main on the shared
// repo, feature branches on a personal copy -- and the repo is told by the last
// segment of the url alone, so no forge has to model it. A tracked remote whose
// url can't be read is skipped; remote-naming reports that.
func checkUpstreams(f *facts) []Finding {
	if f.branchesErr != nil {
		return []Finding{{Check: "upstream-consistency", Severity: SevWarning,
			Message: fmt.Sprintf("could not list branches: %v", f.branchesErr)}}
	}
	byRemote := map[string][]string{}
	for _, b := range f.branches {
		if remote := b.Remote(); remote != "" {
			byRemote[remote] = append(byRemote[remote], b.Name)
		}
	}
	repos := map[string]bool{}
	var groups []string
	for _, remote := range sortedKeys(toSet(byRemote)) {
		url, err := f.remoteURL(remote)
		if err != nil || url == "" {
			continue
		}
		repo := urlRepoName(url)
		repos[repo] = true
		groups = append(groups, fmt.Sprintf("%s (%s) <- %s", remote, repo, abbreviate(byRemote[remote], 3)))
	}
	if len(repos) <= 1 {
		return nil
	}
	return []Finding{{Check: "upstream-consistency", Severity: SevWarning,
		Message: fmt.Sprintf("local branches track remotes of differently-named repos: %s",
			strings.Join(groups, "; "))}}
}

// urlRepoName is the last segment of a remote url without its .git suffix,
// the name git clone would give the directory.
func urlRepoName(url string) string {
	s := strings.TrimSuffix(strings.TrimRight(url, "/"), ".git")
	return s[strings.LastIndexAny(s, "/:")+1:]
}

// abbreviate joins the first limit names, sorted, and counts the rest.
func abbreviate(names []string, limit int) string {
	names = slices.Sorted(slices.Values(names))
	if len(names) <= limit {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s, +%d more", strings.Join(names[:limit], ", "), len(names)-limit)
}

// checkLayout covers the directory/worktree opinions in one pass, since they
// share the worktree list and the canonical repo name:
//
//   - dir-naming: every worktree dir matches "<repo>" or "<repo>-N".
//   - worktree-parent: all worktrees live under one parent dir.
//   - adjacent-worktree: sibling dirs matching the naming pattern that aren't
//     worktrees of this repo (likely stray clones). Names only -- siblings are
//     never opened.
func checkLayout(f *facts) []Finding {
	if f.worktreesErr != nil {
		return []Finding{{Check: "worktree-parent", Severity: SevWarning,
			Message: fmt.Sprintf("could not list worktrees: %v", f.worktreesErr)}}
	}
	wts := f.worktrees
	if len(wts) == 0 {
		return nil
	}

	repoName, nameOK, out := canonicalRepoName(f)

	// The main worktree is listed first; its parent is the canonical home dir.
	mainParent := filepath.Dir(wts[0].Path)
	wtPaths := map[string]bool{}
	parents := map[string][]string{}

	suggested := map[string]bool{}
	for i, wt := range wts {
		if wt.Bare || wt.Prunable {
			continue // bare has no worktree dir; prunable's path is stale
		}
		clean := filepath.Clean(wt.Path)
		wtPaths[clean] = true
		parent := filepath.Dir(clean)
		parents[parent] = append(parents[parent], filepath.Base(clean))

		if nameOK && !MatchesRepoDir(filepath.Base(clean), repoName) {
			out = append(out, Finding{Check: "dir-naming", Severity: SevFixable,
				Message: fmt.Sprintf("worktree dir %q does not match the %q / %q-N pattern", clean, repoName, repoName),
				Fixes:   renameFixes(clean, freeRepoDir(parent, repoName, suggested), i == 0, len(wts) > 1)})
		}
	}

	// worktree-parent: everything should sit next to the main worktree.
	if len(parents) > 1 {
		for _, parent := range sortedKeys(toSet(parents)) {
			if parent == mainParent {
				continue
			}
			out = append(out, Finding{Check: "worktree-parent", Severity: SevWarning,
				Message: fmt.Sprintf("worktree(s) %s live in %q, not next to the main worktree in %q",
					strings.Join(parents[parent], ", "), parent, mainParent)})
		}
	}

	// adjacent-worktree: sibling dirs matching the pattern that aren't worktrees.
	if nameOK {
		entries, err := os.ReadDir(mainParent)
		if err == nil {
			for _, e := range entries {
				if !e.IsDir() || !MatchesRepoDir(e.Name(), repoName) {
					continue
				}
				full := filepath.Join(mainParent, e.Name())
				if wtPaths[full] {
					continue
				}
				out = append(out, Finding{Check: "adjacent-worktree", Severity: SevWarning,
					Message: fmt.Sprintf("dir %q matches the repo naming pattern but is not a worktree of this repo", full)})
			}
		}
	}

	return out
}

// canonicalRepoName derives the repo name (the "REPO" in github.com/USER/REPO)
// agreed on by all known-forge remotes. ok is false when no such remote exists
// (nothing to check against) or when remotes disagree (returned as a warning).
func canonicalRepoName(f *facts) (name string, ok bool, findings []Finding) {
	if f.remotesErr != nil {
		return "", false, nil
	}
	var urls []string
	for _, rem := range f.remotes {
		if url, err := f.remoteURL(rem); err == nil {
			urls = append(urls, url)
		}
	}
	names := ForgeRepoNames(urls)
	switch len(names) {
	case 0:
		return "", false, nil
	case 1:
		return names[0], true, nil
	default:
		return "", false, []Finding{{Check: "dir-naming", Severity: SevWarning,
			Message: fmt.Sprintf("forge remotes disagree on the repo name (%s); cannot check directory naming",
				strings.Join(names, ", "))}}
	}
}

// ForgeRepoNames collects the distinct repo names (the "REPO" in
// github.com/USER/REPO) named by the given remote urls, sorted. Urls on an
// unmodelled forge contribute nothing.
func ForgeRepoNames(urls []string) []string {
	seen := map[string]bool{}
	for _, url := range urls {
		if ref, ok := git.ParseRepoRef(url); ok && ref.Forge != git.ForgeUnknown {
			seen[ref.Repo()] = true
		}
	}
	return sortedKeys(seen)
}

// freeRepoDir returns the first of <repo>, <repo>-2, <repo>-3... in parent that
// doesn't exist and isn't in taken, and adds it to taken.
func freeRepoDir(parent, repo string, taken map[string]bool) string {
	dir := filepath.Join(parent, repo)
	for n := 2; ; n++ {
		if _, err := os.Lstat(dir); err != nil && !taken[dir] {
			taken[dir] = true
			return dir
		}
		dir = filepath.Join(parent, fmt.Sprintf("%s-%d", repo, n))
	}
}

// renameFixes returns the commands that rename a worktree's dir. Git records
// where the worktrees are, so a linked worktree has to be moved by git, and moving
// the main one breaks the linked ones until a repair.
func renameFixes(from, to string, isMain, hasLinked bool) []string {
	if !isMain {
		return []string{fmt.Sprintf("git worktree move %s %s", shellQuote(from), shellQuote(to))}
	}
	fixes := []string{fmt.Sprintf("mv %s %s", shellQuote(from), shellQuote(to))}
	if hasLinked {
		fixes = append(fixes, fmt.Sprintf("git -C %s worktree repair", shellQuote(to)))
	}
	return fixes
}

// shellQuote quotes s for a POSIX shell or fish, if it needs it. Backslashes go
// outside the quotes, since fish takes \\ and \' inside them as escapes.
func shellQuote(s string) string {
	plain := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("/._-+:@%,", r)
	}
	if s != "" && strings.IndexFunc(s, func(r rune) bool { return !plain(r) }) == -1 {
		return s
	}
	return "'" + strings.NewReplacer("'", `'"'"'`, `\`, `'\\'`).Replace(s) + "'"
}

// MatchesRepoDir reports whether base is "<repo>" or "<repo>-N" for a positive
// integer N (the worktree-sibling naming pattern: foo, foo-2, foo-3). It is
// exported because gg clone shares this dir-naming rule, so the two agree on
// what a clean dir looks like.
func MatchesRepoDir(base, repo string) bool {
	_, ok := RepoDirIndex(base, repo)
	return ok
}

// RepoDirIndex is MatchesRepoDir with the number: "<repo>" is 1, "<repo>-N" is
// N. Leading zeros are accepted ("foo-02" is 2), so two dirs can map to one
// index; callers decide.
func RepoDirIndex(base, repo string) (int, bool) {
	if base == repo {
		return 1, true
	}
	rest, ok := strings.CutPrefix(base, repo+"-")
	if !ok || rest == "" {
		return 0, false
	}
	for _, c := range rest {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 1 {
		return 0, false
	}
	return n, true
}

// checkPRBranchNaming flags local branches using the old "pr-N" scheme (gg now
// names PR branches pr/<remote>/<number>). When the remote is unambiguous -- a
// sole remote, or a sole forge remote -- it's fixable with a rename; the new
// name lets pr.ReadMeta's name fallback drive gg pull. With several remotes the
// remote can't be inferred, so it's a warning.
func checkPRBranchNaming(f *facts) []Finding {
	if f.branchesErr != nil {
		return []Finding{{Check: "pr-branch-naming", Severity: SevWarning,
			Message: fmt.Sprintf("could not list branches: %v", f.branchesErr)}}
	}
	var numbers []int
	var names []string
	for _, b := range f.branches {
		if n, ok := oldPRNumber(b.Name); ok {
			numbers = append(numbers, n)
			names = append(names, b.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}

	remote, remoteOK := singleForgeRemote(f)
	var out []Finding
	for i, b := range names {
		if remoteOK {
			newName := pr.BranchName(remote, numbers[i])
			out = append(out, Finding{Check: "pr-branch-naming", Severity: SevFixable,
				Message: fmt.Sprintf("branch %q uses the old pr-N naming; gg now names PR branches pr/<remote>/<number>", b),
				Fixes:   []string{fmt.Sprintf("git branch -m %s %s", shellQuote(b), shellQuote(newName))}})
		} else {
			out = append(out, Finding{Check: "pr-branch-naming", Severity: SevWarning,
				Message: fmt.Sprintf("branch %q uses the old pr-N naming; rename to pr/<remote>/%d (which remote is ambiguous -- several configured)", b, numbers[i])})
		}
	}
	return out
}

// oldPRNumber returns the PR number if b is exactly "pr-<digits>" (the old gg
// PR branch scheme), and whether it matched.
func oldPRNumber(b string) (int, bool) {
	rest, ok := strings.CutPrefix(b, "pr-")
	if !ok || rest == "" {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

// singleForgeRemote returns the remote to rename a PR branch against: the sole
// remote if there's exactly one, else the sole forge remote if exactly one.
// ok is false when the choice is ambiguous.
func singleForgeRemote(f *facts) (string, bool) {
	if f.remotesErr != nil {
		return "", false
	}
	if len(f.remotes) == 1 {
		return f.remotes[0], true
	}
	var forge []string
	for _, name := range f.remotes {
		url, err := f.remoteURL(name)
		if err != nil {
			continue
		}
		if ref, ok := git.ParseRepoRef(url); ok && ref.Forge != git.ForgeUnknown {
			forge = append(forge, name)
		}
	}
	if len(forge) == 1 {
		return forge[0], true
	}
	return "", false
}

// checkPrunableWorktrees flags worktrees git has marked prunable (registered but
// their dir is gone). One prune clears them all.
func checkPrunableWorktrees(f *facts) []Finding {
	if f.worktreesErr != nil {
		return nil // checkLayout already surfaces a failed worktree listing
	}
	var stale []string
	for _, wt := range f.worktrees {
		if wt.Prunable {
			stale = append(stale, wt.Path)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	sort.Strings(stale)
	return []Finding{{Check: "prunable-worktree", Severity: SevFixable,
		Message: fmt.Sprintf("registered worktree(s) no longer on disk: %s", strings.Join(stale, ", ")),
		Fixes:   []string{"git worktree prune"}}}
}

// checkGoneUpstreams warns about branches whose upstream was deleted on the
// remote. Whether to unset tracking or delete the branch is intent gg can't
// guess, so it's a warning offering both. -d rather than -D so an unmerged
// branch (e.g. after a squash merge) stops at git's own check.
func checkGoneUpstreams(f *facts) []Finding {
	if f.branchesErr != nil {
		return nil // checkUpstreams surfaces branch-listing failures
	}
	var out []Finding
	for _, b := range f.branches {
		if !b.Gone {
			continue
		}
		out = append(out, Finding{Check: "gone-upstream", Severity: SevWarning,
			Message: fmt.Sprintf("branch %q tracks an upstream that no longer exists on the remote", b.Name),
			Fixes:   []string{"git branch --unset-upstream " + shellQuote(b.Name), "git branch -d " + shellQuote(b.Name)}})
	}
	return out
}

// checkUntrackedNamesakes flags branches that track nothing while a remote
// holds a branch of the same name -- what a push without -u leaves, and why gg
// pull would report no upstream for a branch with an open PR. One namesake is
// fixable; several are a warning, since which remote is meant is intent.
func checkUntrackedNamesakes(f *facts) []Finding {
	if f.branchesErr != nil {
		return nil // checkUpstreams surfaces branch-listing failures
	}
	if f.remoteBranchesErr != nil {
		return []Finding{{Check: "untracked-namesake", Severity: SevWarning,
			Message: fmt.Sprintf("could not list remote branches: %v", f.remoteBranchesErr)}}
	}
	var out []Finding
	for _, b := range f.branches {
		// a configured remote with an empty short upstream is a narrow fetch
		// refspec, not a missing upstream.
		if b.Upstream != "" || b.UpstreamRemote != "" {
			continue
		}
		remotes := git.NamesakeRemotes(f.remoteBranches, b.Name)
		switch len(remotes) {
		case 0:
			continue
		case 1:
			out = append(out, Finding{Check: "untracked-namesake", Severity: SevFixable,
				Message: fmt.Sprintf("branch %q tracks nothing, but %s/%s exists", b.Name, remotes[0], b.Name),
				Fixes:   []string{setUpstreamFix(remotes[0], b.Name)}})
		default:
			out = append(out, Finding{Check: "untracked-namesake", Severity: SevWarning,
				Message: fmt.Sprintf("branch %q tracks nothing, but exists on several remotes (%s)",
					b.Name, strings.Join(remotes, ", ")),
				Fixes: setUpstreamFixes(remotes, b.Name)})
		}
	}
	return out
}

// checkMismatchedUpstreams flags branches tracking a differently-named remote
// branch -- typically <remote>/main, inherited from cutting the branch off it
// -- while a namesake exists on a remote. gg pull does not pull through such an
// upstream, and offers this same retarget. A warning, not fixable: tracking main
// can be deliberate. The namesake on the tracked remote is preferred as the fix.
func checkMismatchedUpstreams(f *facts) []Finding {
	if f.branchesErr != nil || f.remoteBranchesErr != nil {
		return nil // checkUpstreams / checkUntrackedNamesakes surface these
	}
	var out []Finding
	for _, b := range f.branches {
		remote := b.Remote()
		if remote == "" || b.UpstreamBranch() == b.Name {
			continue
		}
		remotes := git.NamesakeRemotes(f.remoteBranches, b.Name)
		if len(remotes) == 0 {
			continue
		}
		if slices.Contains(remotes, remote) {
			remotes = []string{remote}
		}
		out = append(out, Finding{Check: "mismatched-upstream", Severity: SevWarning,
			Message: fmt.Sprintf("branch %q tracks %s, but %s/%s exists", b.Name, b.Upstream, remotes[0], b.Name),
			Fixes:   setUpstreamFixes(remotes, b.Name)})
	}
	return out
}

func setUpstreamFix(remote, branch string) string {
	return fmt.Sprintf("git branch --set-upstream-to=%s %s", shellQuote(remote+"/"+branch), shellQuote(branch))
}

func setUpstreamFixes(remotes []string, branch string) []string {
	fixes := make([]string, 0, len(remotes))
	for _, remote := range remotes {
		fixes = append(fixes, setUpstreamFix(remote, branch))
	}
	return fixes
}

// checkReservedRemoteNames flags a remote named "local". gg names local
// branches local/<branch> in its messages, as if "local" were a remote, so a
// real remote of that name makes every such message ambiguous. The fix is a
// rename; to the forge owner when the url names one (remote-naming's rule), to
// a placeholder otherwise.
func checkReservedRemoteNames(f *facts) []Finding {
	if f.remotesErr != nil {
		return nil // remote-naming surfaces remote-listing failures
	}
	for _, name := range f.remotes {
		if name != "local" {
			continue
		}
		target := "<name>"
		if url, err := f.remoteURL(name); err == nil {
			if ref, ok := git.ParseRepoRef(url); ok && ref.Forge != git.ForgeUnknown {
				target = shellQuote(ref.Owner())
			}
		}
		return []Finding{{Check: "reserved-remote-name", Severity: SevWarning,
			Message: `remote "local" collides with how gg names local branches (local/<branch>)`,
			Fixes:   []string{"git remote rename local " + target}}}
	}
	return nil
}

// checkDuplicateRemotes warns when two remotes point at the same url -- usually
// a leftover from a rename that added rather than renamed.
func checkDuplicateRemotes(f *facts) []Finding {
	if f.remotesErr != nil {
		return nil // remote-naming surfaces remote-listing failures
	}
	byURL := map[string][]string{}
	for _, name := range f.remotes {
		url, err := f.remoteURL(name)
		if err != nil {
			continue
		}
		byURL[url] = append(byURL[url], name)
	}
	var out []Finding
	for _, url := range sortedKeys(toSet(byURL)) {
		names := byURL[url]
		if len(names) < 2 {
			continue
		}
		sort.Strings(names)
		out = append(out, Finding{Check: "duplicate-remote", Severity: SevWarning,
			Message: fmt.Sprintf("remotes %s point at the same url %q", strings.Join(names, ", "), url)})
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func toSet[V any](m map[string]V) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}
