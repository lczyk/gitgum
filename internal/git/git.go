package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/lczyk/gitgum/internal/strutil"
)

// Repo is a git repository identified by an absolute path. The zero value
// addresses the current working directory, matching the CLI's natural binding.
// Tests should construct Repo{Dir: tmpdir} and use the methods so they can
// run in parallel without sharing process cwd.
type Repo struct {
	Dir string
}

// FileStatus represents the status of a file in git.
type FileStatus int

const (
	FileUntracked FileStatus = iota
	FileModified
	FileStaged
	FileDeleted
	FileUnknown
)

func parseFileStatus(statusCode string) FileStatus {
	if len(statusCode) < 2 {
		return FileUnknown
	}
	if statusCode[0] == '?' && statusCode[1] == '?' {
		return FileUntracked
	}
	if statusCode[0] != ' ' && statusCode[0] != '?' {
		if statusCode[0] == 'D' {
			return FileDeleted
		}
		return FileStaged
	}
	if statusCode[1] != ' ' && statusCode[1] != '?' {
		return FileModified
	}
	return FileUnknown
}

// run is a thin wrapper that calls runRead with a background context and
// trims whitespace from stdout/stderr. Most existing callers expect
// trimmed output (single-line refs, branch names); porcelain consumers
// that need raw output call runRead directly.
func (r Repo) run(args ...string) (string, string, error) {
	stdout, stderr, err := r.runRead(context.Background(), args...)
	return strings.TrimSpace(stdout), strings.TrimSpace(stderr), err
}

// Run is the exported read-only entry point for one-off git invocations:
// trimmed stdout/stderr, background context. Specific named helpers
// (GetCurrentBranch, LsRemote, etc.) are preferred where they exist; this keeps
// every read routed through the same chokepoint even for invocations that don't
// yet have a dedicated helper.
func (r Repo) Run(args ...string) (string, string, error) {
	return r.run(args...)
}

// RunRaw is Run with stdout as git wrote it, for -z listings, where a file name
// can start with a space.
func (r Repo) RunRaw(args ...string) (string, string, error) {
	return r.runRead(context.Background(), args...)
}

// RunWrite is the exported write entry point. Output is captured (not
// streamed); callers TrimSpace as needed. Use for write invocations that don't
// need live progress (e.g. branch -d, reset --hard).
func (r Repo) RunWrite(args ...string) (string, string, error) {
	return r.runWrite(context.Background(), args...)
}

// RunWriteStream is the streaming counterpart to RunWrite, for write
// invocations whose progress / hook output the user wants live (push,
// fetch, commit, tag). Only the exit status comes back: git's output has
// already reached the user, so an error built from this must add context
// rather than restate what was printed.
func (r Repo) RunWriteStream(args ...string) error {
	return r.runWriteStreaming(context.Background(), args...)
}

// GetFileStatus returns the status of a file in git.
func (r Repo) GetFileStatus(file string) (FileStatus, error) {
	stdout, _, err := r.runRead(context.Background(), "status", "--porcelain", file)
	if err != nil || stdout == "" {
		return FileUnknown, err
	}
	return parseFileStatus(stdout), nil
}

// CheckInRepo verifies we're inside a git repository.
func (r Repo) CheckInRepo() error {
	if _, _, err := r.run("rev-parse", "--is-inside-work-tree"); err != nil {
		return fmt.Errorf("not inside a git repository")
	}
	return nil
}

// LocalBranch is one local branch and what it tracks.
type LocalBranch struct {
	Name string
	// Upstream is the configured upstream written "<remote>/<branch>", empty
	// when the branch tracks nothing. A branch tracking another local branch
	// (branch.<name>.remote = ".") has no remote half, so it arrives bare.
	Upstream string
	// UpstreamRemote is branch.<name>.remote as git resolves it: a remote name,
	// "." for a branch tracking a local one, empty when untracked.
	UpstreamRemote string
	// Track is git's own summary of the divergence from Upstream, brackets
	// included: "[ahead 2, behind 1]", "[gone]", or empty when in sync or
	// untracked. Kept verbatim because `git status --branch` prints this same
	// string, so reproducing that line means not reformatting it.
	Track string
	// Hash is the abbreviated object name of the branch tip.
	Hash string
	// Subject is the first line of the tip commit's message.
	Subject string
	// WorktreePath is the worktree that has this branch checked out, empty when
	// none does. Any worktree counts, the current one included -- git refuses
	// to check a branch out twice, whichever of them holds it.
	WorktreePath string
	// Head marks the branch HEAD points at, false on a detached or unborn HEAD.
	Head bool
	// Gone marks an upstream that is configured but no longer on the remote.
	Gone bool
}

// Remote is the remote half of the upstream, empty when there is none. A
// local upstream has no remote half, whatever slashes its branch name holds.
func (b LocalBranch) Remote() string {
	if b.Upstream == "" || b.UpstreamRemote == "." {
		return ""
	}
	return b.UpstreamRemote
}

// UpstreamBranch is the branch half of the upstream, empty when there is none.
// Cut on the remote name rather than the first '/', since a branch name may
// hold slashes and a remote name may not.
func (b LocalBranch) UpstreamBranch() string {
	if remote := b.Remote(); remote != "" {
		branch, _ := strings.CutPrefix(b.Upstream, remote+"/")
		return branch
	}
	return b.Upstream
}

// NamesakeRemote is the remote whose branch of this same name is the upstream,
// empty when the branch tracks nothing or a branch of another name -- the
// <remote>/main it was cut off, say. Only then is the branch one that
// "(remote/)name" can stand for.
func (b LocalBranch) NamesakeRemote() string {
	if remote := b.Remote(); remote != "" && b.Upstream == remote+"/"+b.Name {
		return remote
	}
	return ""
}

// localBranchFormat names every field any caller of LocalBranches wants. It is
// one format rather than several because iterating the refs costs the same
// whichever fields are asked for, while asking twice costs a second walk.
//
// Fields are tab-separated because git rejects control characters in a ref
// name, so a tab cannot appear in one -- while %(upstream:track) holds spaces
// ("[ahead 1, behind 2]") and so cannot be split on those. The subject goes
// last, being the only field whose content git does not constrain.
const localBranchFormat = "--format=" +
	"%(HEAD)%09%(refname:lstrip=2)%09%(objectname:short)%09" +
	"%(upstream:short)%09%(upstream:remotename)%09%(upstream:track)%09%(worktreepath)%09%(contents:subject)"

// LocalBranches lists every local branch and what is known about it, in one
// read. Asking per branch is one subprocess each.
//
// for-each-ref rather than `git branch`: the latter pads its columns to the
// longest branch name, emits a "(HEAD detached at abc1234)" pseudo-entry that
// is not a branch, and honours branch.sort -- all of which a caller would then
// have to parse back out of a layout meant for a reader.
//
// It reads through runRead rather than run because run trims: %(HEAD) is a
// space on every branch but the current one, and trimming the first record's
// would shift its fields along by one.
func (r Repo) LocalBranches() ([]LocalBranch, error) {
	stdout, _, err := r.runRead(context.Background(), "for-each-ref", localBranchFormat, "refs/heads")
	if err != nil {
		return nil, err
	}
	var out []LocalBranch
	for line := range strings.SplitSeq(stdout, "\n") {
		head, rest, ok := strings.Cut(line, "\t")
		if !ok {
			continue // trailing newline
		}
		name, rest, _ := strings.Cut(rest, "\t")
		if name == "" {
			continue
		}
		hash, rest, _ := strings.Cut(rest, "\t")
		upstream, rest, _ := strings.Cut(rest, "\t")
		upstreamRemote, rest, _ := strings.Cut(rest, "\t")
		track, rest, _ := strings.Cut(rest, "\t")
		worktree, subject, _ := strings.Cut(rest, "\t")
		out = append(out, LocalBranch{
			Name:           name,
			Upstream:       upstream,
			UpstreamRemote: upstreamRemote,
			Track:          track,
			Hash:           hash,
			Subject:        strutil.Printable(subject),
			WorktreePath:   worktree,
			Head:           head == "*",
			Gone:           track == "[gone]",
		})
	}
	return out, nil
}

// HeadLine reproduces the "## ..." summary that `git status --branch` opens
// with, from refs alone. It hands back the listing it read as well, since a
// caller that goes on to describe a detached HEAD wants the same branches.
//
// status reaches that line only after refreshing the index, which stats every
// tracked file -- seconds on a large tree, spent for a line that describes no
// file. %(upstream:track) is the same string status prints in the brackets, so
// the two agree by construction rather than by translation.
func (r Repo) HeadLine() (line string, branches []LocalBranch, err error) {
	branches, err = r.LocalBranches()
	if err != nil {
		return "", nil, err
	}
	for _, b := range branches {
		if !b.Head {
			continue
		}
		line = "## " + b.Name
		if b.Upstream != "" {
			line += "..." + b.Upstream
		}
		if b.Track != "" {
			line += " " + b.Track
		}
		return line, branches, nil
	}
	// Nothing carries the marker: HEAD is either detached, or on a branch that
	// has no commit yet and so has no ref to be marked.
	if unborn, _, err := r.run("symbolic-ref", "--short", "HEAD"); err == nil && unborn != "" {
		return "## No commits yet on " + unborn, branches, nil
	}
	return "## HEAD (no branch)", branches, nil
}

// GetRemotes returns a list of git remotes.
func (r Repo) GetRemotes() ([]string, error) {
	stdout, _, err := r.run("remote")
	if err != nil {
		return nil, err
	}
	return strutil.SplitTrimmedLines(stdout), nil
}

// RemoteBranches lists every remote-tracking branch, bucketed by the remote
// owning it. One listing covers every remote, since git reads them all
// whichever one a caller names.
//
// %(refname) rather than %(refname:short): the short form renders
// refs/remotes/origin/HEAD as bare "origin", which reads as a branch named
// after the remote. A non-empty %(symref) is what actually marks that entry,
// and it is a symref to the remote's default branch rather than a branch of
// its own.
//
// A remote name cannot contain '/', so the first segment after the prefix
// names the remote and the rest is the branch -- which may itself contain '/'.
//
// runRead rather than run for the same reason as LocalBranches: %(symref) is
// empty on every ordinary branch, so trimming would eat the last record's
// separator along with it.
func (r Repo) RemoteBranches() (map[string][]string, error) {
	stdout, _, err := r.runRead(context.Background(),
		"for-each-ref", "--format=%(refname)%09%(symref)", "refs/remotes")
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for line := range strings.SplitSeq(stdout, "\n") {
		refname, symref, ok := strings.Cut(line, "\t")
		if !ok || symref != "" {
			continue
		}
		rest, ok := strings.CutPrefix(refname, "refs/remotes/")
		if !ok {
			continue
		}
		remote, branch, ok := strings.Cut(rest, "/")
		if !ok || branch == "" {
			continue
		}
		out[remote] = append(out[remote], branch)
	}
	return out, nil
}

// NamesakeRemotes picks out of a RemoteBranches listing the remotes holding a
// branch of exactly this name, sorted.
func NamesakeRemotes(byRemote map[string][]string, branch string) []string {
	var out []string
	for remote, branches := range byRemote {
		if slices.Contains(branches, branch) {
			out = append(out, remote)
		}
	}
	slices.Sort(out)
	return out
}

// GetBranchUpstream returns the remote and branch name of the upstream for a local branch.
// Returns ("", "", nil) if the branch has no upstream configured. Uses for-each-ref
// rather than rev-parse @{u} so a "gone" upstream (config still set, remote ref pruned)
// returns the configured names instead of erroring.
//
// A branch tracking another local branch has the remote ".", and its upstream
// short name is then the bare branch -- no "<remote>/" to cut on -- so the
// remote is read from its own field rather than split off the short name.
func (r Repo) GetBranchUpstream(branch string) (remote string, remoteBranch string, err error) {
	stdout, _, err := r.run("for-each-ref", "--format=%(upstream:remotename)\t%(upstream:short)", "refs/heads/"+branch)
	if err != nil {
		return "", "", err
	}
	remote, short, _ := strings.Cut(stdout, "\t")
	if short == "" {
		return "", "", nil
	}
	if remote == "." {
		return remote, short, nil
	}
	remoteBranch, ok := strings.CutPrefix(short, remote+"/")
	if remote == "" || !ok {
		return "", "", fmt.Errorf("unexpected upstream format: %s", stdout)
	}
	return remote, remoteBranch, nil
}

// GetBranchTrackingRemote returns the remote that a local branch tracks, or "" if none.
func (r Repo) GetBranchTrackingRemote(branch string) (string, error) {
	remote, _, err := r.GetBranchUpstream(branch)
	return remote, err
}

// TrackedRemoteCounts counts, per remote, the local branches whose upstream
// lives there. It reads %(upstream:remotename) alone rather than going through
// LocalBranches, whose track field walks history for every tracked branch.
func (r Repo) TrackedRemoteCounts() (map[string]int, error) {
	stdout, _, err := r.run("for-each-ref", "--format=%(upstream:remotename)", "refs/heads")
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, remote := range strutil.SplitTrimmedLines(stdout) {
		counts[remote]++
	}
	return counts, nil
}

// GetBranchPushTarget returns where a plain `git push` from branch would go,
// as "<remote>/<branch>", or "" when git names no destination -- as with
// push.default=simple and an upstream of another name, or push.default=nothing.
func (r Repo) GetBranchPushTarget(branch string) (string, error) {
	stdout, _, err := r.run("for-each-ref", "--format=%(push:short)", "refs/heads/"+branch)
	return stdout, err
}

// RefExists reports whether ref resolves to a commit in this repo. Unlike
// GetCommitHash it treats "no such ref" as a plain false rather than an error,
// so callers can probe for a ref they may still need to fetch.
func (r Repo) RefExists(ref string) bool {
	_, _, err := r.run("rev-parse", "--verify", "--quiet", ref+"^{commit}")
	return err == nil
}

// GetCommitHash returns the commit hash for a ref.
func (r Repo) GetCommitHash(ref string) (string, error) {
	stdout, _, err := r.run("rev-parse", ref)
	return stdout, err
}

// EmptyTree returns the object id of the repo's empty tree, computed for its
// hash algorithm (works for both sha1 and sha256 repos, unlike hardcoding the
// well-known sha1 value). Diffing it against HEAD yields every tracked file as
// an addition -- the whole-tree diffstat gg clone prints.
//
// Unix-only: it hashes /dev/null for the empty input, the portable spelling
// (--stdin) needing a stdin-capable runner the read chokepoint doesn't have.
// Callers treat failure as "no diffstat", so elsewhere this goes quiet rather
// than breaking.
func (r Repo) EmptyTree() (string, error) {
	stdout, stderr, err := r.run("hash-object", "-t", "tree", "/dev/null")
	if err != nil {
		return "", fmt.Errorf("git hash-object empty tree: %w: %s", err, stderr)
	}
	return stdout, nil
}

// HasObject reports whether an object is present locally. On a shallow clone
// this is how you tell "outside the boundary" from "does not exist", since a
// missing commit is not even a valid revision there -- rev-parse and merge-base
// both refuse it rather than answering.
func (r Repo) HasObject(sha string) bool {
	_, _, err := r.run("cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// IsShallow reports whether the repo has a truncated history.
func (r Repo) IsShallow() bool {
	stdout, _, err := r.run("rev-parse", "--is-shallow-repository")
	return err == nil && stdout == "true"
}

// Subjects maps each of the given commits to its subject line, in one read.
// A sha with no object is left out rather than failing the batch, matching
// what a caller decorating a list wants: the row it could not name renders
// without a subject, and the rest still get theirs.
func (r Repo) Subjects(shas []string) (map[string]string, error) {
	if len(shas) == 0 {
		return map[string]string{}, nil
	}
	args := append([]string{"log", "--ignore-missing", "--no-walk", "--format=%H%x09%s"}, shas...)
	stdout, _, err := r.run(args...)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(shas))
	for line := range strings.SplitSeq(stdout, "\n") {
		sha, subject, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		out[sha] = strutil.Printable(subject)
	}
	return out, nil
}

// CommitDate returns a commit's committer date in strict ISO 8601, the form
// --shallow-since accepts.
func (r Repo) CommitDate(rev string) (string, error) {
	stdout, stderr, err := r.run("log", "-1", "--format=%cI", rev)
	if err != nil {
		return "", fmt.Errorf("git log %s: %w: %s", rev, err, stderr)
	}
	return stdout, nil
}

// BranchExists checks if a local branch exists.
func (r Repo) BranchExists(branch string) bool {
	stdout, _, err := r.run("branch", "--list", branch, "--format=%(refname:short)")
	return err == nil && stdout != ""
}

// BranchRev returns the full ref name of a branch, for git commands where the plain
// name could also mean a tag. "HEAD", which GetCurrentBranch returns when HEAD is
// detached, stays as it is.
func BranchRev(branch string) string {
	if branch == "HEAD" {
		return branch
	}
	return "refs/heads/" + branch
}

// BranchTip returns the commit of a branch, or "" if there is no such branch.
func (r Repo) BranchTip(branch string) (string, error) {
	ref := BranchRev(branch)
	stdout, _, err := r.run("for-each-ref", "--format=%(refname) %(objectname)", ref)
	for line := range strings.SplitSeq(stdout, "\n") {
		if tip, ok := strings.CutPrefix(line, ref+" "); ok {
			return tip, err
		}
	}
	return "", err
}

// Unborn reports whether HEAD is on a branch that has no commit yet.
func (r Repo) Unborn() (bool, error) {
	ref, _, err := r.run("symbolic-ref", "HEAD")
	if err != nil {
		return false, err
	}
	tip, err := r.BranchTip(strings.TrimPrefix(ref, "refs/heads/"))
	return err == nil && tip == "", err
}

// GetCurrentBranch returns the name of the current branch, or "HEAD" if HEAD is
// detached. Not --abbrev-ref, which returns heads/<name> if a tag has that name.
func (r Repo) GetCurrentBranch() (string, error) {
	stdout, _, err := r.run("rev-parse", "--symbolic-full-name", "HEAD")
	return strings.TrimPrefix(stdout, "refs/heads/"), err
}

// GetCurrentBranchUpstream returns the upstream tracking branch for the current branch.
// Returns ("", nil) if the current branch has no upstream configured.
//
// rev-parse @{u} is the fast path, but it fatals whenever it cannot hand back a
// live remote-tracking ref -- and it has a different message for each way that
// happens, none of which distinguishes "no upstream" from "upstream you just
// can't see yet":
//
//   - "not stored as a remote-tracking branch": the remote's fetch refspec
//     doesn't map the branch (what a --single-branch or shallow clone leaves
//     every branch but the one it cloned in).
//   - "ambiguous argument '@{u}': unknown revision": the refspec maps it, but
//     the ref has never been fetched, or was pruned out from under the config.
//
// Whitelisting those strings is a losing game, so any failure falls through to
// the config pair, which is where git actually records an upstream, and whose
// silence is the only reliable "there isn't one" -- a detached or unborn HEAD
// included.
func (r Repo) GetCurrentBranchUpstream() (string, error) {
	if stdout, _, err := r.run("rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		return stdout, nil
	}
	return r.currentBranchUpstreamFromConfig()
}

// currentBranchUpstreamFromConfig rebuilds "<remote>/<branch>" straight from
// branch.<name>.remote and .merge. Neither rev-parse @{u} nor for-each-ref's
// %(upstream) can help here: both resolve through the remote's fetch refspec and
// come up empty when it doesn't map the branch. The config pair is where git
// actually records the upstream, so it survives a narrow refspec.
func (r Repo) currentBranchUpstreamFromConfig() (string, error) {
	branch, err := r.GetCurrentBranch()
	if err != nil {
		return "", err
	}
	remote, err := r.BranchConfigGet(branch, "remote")
	if err != nil {
		return "", err
	}
	merge, err := r.BranchConfigGet(branch, "merge")
	if err != nil || remote == "" || merge == "" {
		return "", err
	}
	merge = strings.TrimPrefix(merge, "refs/heads/")
	if remote == "." { // upstream is a local branch; there is no remote to prefix.
		return merge, nil
	}
	return remote + "/" + merge, nil
}

// RemoteBranchReachability distinguishes "branch missing on remote" from
// "remote itself couldn't be reached", so callers can give a precise
// warning instead of conflating the two. `ls-remote --exit-code` exits 2
// specifically for "remote reachable, no matching ref"; any other non-zero
// exit (auth failure, DNS/network error, etc.) means the remote itself
// couldn't be queried. It asks for the full ref, since for a bare name
// ls-remote also reports a branch called other/name.
func (r Repo) RemoteBranchReachability(remote, branch string) (exists, reachable bool) {
	_, _, err := r.runReadNet(context.Background(), "ls-remote", "--exit-code", "--heads", remote, "refs/heads/"+branch)
	if err == nil {
		return true, true
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 {
		return false, true
	}
	return false, false
}

// IsBranchAheadOfRemote reports whether localBranch has commits not in
// remoteBranch. rev-list --count rather than a log whose output is tested for
// emptiness: the question is a number, and counting stops git formatting
// commits nobody reads.
func (r Repo) IsBranchAheadOfRemote(localBranch, remoteBranch string) (bool, error) {
	stdout, _, err := r.run("rev-list", "--count", remoteBranch+".."+localBranch)
	if err != nil {
		return false, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(stdout))
	if err != nil {
		return false, fmt.Errorf("counting commits in %s..%s: %w", remoteBranch, localBranch, err)
	}
	return n > 0, nil
}

// AheadBehind counts how far each of two refs has gone that the other has not.
// One symmetric-difference count answers both directions, which is what a
// caller deciding "diverged, or merely behind" is asking.
func (r Repo) AheadBehind(local, other string) (ahead, behind int, err error) {
	stdout, _, err := r.run("rev-list", "--left-right", "--count", local+"..."+other)
	if err != nil {
		return 0, 0, err
	}
	left, right, ok := strings.Cut(strings.TrimSpace(stdout), "\t")
	if !ok {
		return 0, 0, fmt.Errorf("unexpected rev-list count output: %q", stdout)
	}
	if ahead, err = strconv.Atoi(left); err != nil {
		return 0, 0, fmt.Errorf("counting commits ahead of %s: %w", other, err)
	}
	if behind, err = strconv.Atoi(right); err != nil {
		return 0, 0, fmt.Errorf("counting commits behind %s: %w", other, err)
	}
	return ahead, behind, nil
}

// GetDefaultBranch returns the repo's default branch, e.g. "main" or
// "master". Resolution order:
//  1. Symbolic ref of any remote's HEAD (origin first if present, otherwise
//     the first remote alphabetically).
//  2. Local branch named "main" or "master", in that order.
//
// Returns an error if none of the above resolve.
func (r Repo) GetDefaultBranch() (string, error) {
	remotes, _ := r.GetRemotes()
	// Prefer origin if listed.
	ordered := make([]string, 0, len(remotes))
	for _, name := range remotes {
		if name == "origin" {
			ordered = append([]string{name}, ordered...)
		} else {
			ordered = append(ordered, name)
		}
	}
	for _, name := range ordered {
		out, _, err := r.run("symbolic-ref", "--short", "refs/remotes/"+name+"/HEAD")
		if err == nil && out != "" {
			// out is like "origin/main"; strip the remote prefix.
			if _, branch, ok := strings.Cut(out, "/"); ok {
				return branch, nil
			}
		}
	}
	for _, candidate := range []string{"main", "master"} {
		if r.BranchExists(candidate) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("could not determine default branch")
}
