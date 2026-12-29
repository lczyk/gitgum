package commands

import (
	"bufio"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/ui"
)

// ReleaseCommand bumps the repo's VERSION or REVISION file,
// commits the bump, and creates an annotated tag. The default branch is
// detected dynamically (origin's HEAD, then "main"/"master" if present);
// running off it prompts (default no). Tracked uncommitted changes prompt
// to auto-stash (partial-hunk staging preserved on restore). Push is left
// manual so the result can be inspected.
type ReleaseCommand struct {
	cmdIO
	Force bool `short:"f" long:"force" description:"Release even if HEAD is already a release"`
	Args  struct {
		Bump string `positional-arg-name:"BUMP" choice:"patch" choice:"minor" choice:"major" choice:"revision" required:"yes"`
	} `positional-args:"yes"`
}

const (
	versionFileName  = "VERSION"
	revisionFileName = "REVISION"
)

func (r *ReleaseCommand) Execute(args []string) error {
	bump := r.Args.Bump
	repo := r.repo()

	if err := repo.CheckInRepo(); err != nil {
		return err
	}
	root, err := repoRoot(repo)
	if err != nil {
		return err
	}
	// Git lists and takes paths relative to its directory, so run it from the root.
	r.Repo = git.Repo{Dir: root}
	repo = r.repo()
	versionPath := filepath.Join(root, versionFileName)
	revisionPath := filepath.Join(root, revisionFileName)
	hasVersion := regularFileExists(versionPath)
	hasRevision := regularFileExists(revisionPath)
	if hasVersion && hasRevision {
		return fmt.Errorf("both VERSION and REVISION present at repo root; pick one")
	}
	if !hasVersion && !hasRevision {
		return fmt.Errorf("no VERSION or REVISION file at repo root")
	}
	isRevision := hasRevision
	if isRevision && bump != "revision" {
		return fmt.Errorf("REVISION repo: use `gg release revision` (got %q)", bump)
	}
	if !isRevision && bump == "revision" {
		return fmt.Errorf("VERSION repo: use `gg release patch|minor|major`")
	}

	branch, err := repo.GetCurrentBranch()
	if err != nil {
		return fmt.Errorf("get current branch: %w", err)
	}
	defaultBranch, err := repo.GetDefaultBranch()
	if err != nil {
		return fmt.Errorf("determine default branch: %w", err)
	}
	if branch != defaultBranch {
		confirmed, err := r.sel().Confirm(fmt.Sprintf("Not on %s (current: %s). Release anyway?", defaultBranch, branch), false)
		if err != nil {
			return err
		}
		if !confirmed {
			return fmt.Errorf("aborted: not on %s branch", defaultBranch)
		}
	}
	remote := branchPushRemote(repo, branch)

	if state, ok := alreadyReleased(repo); ok && !r.Force {
		fmt.Fprintf(r.out(), "Already released: HEAD is %q (tag %s already at HEAD).\n", state.subject, state.tag)
		fmt.Fprintf(r.out(), "Nothing to do. To publish:\n")
		fmt.Fprintf(r.out(), "  %s\n", formatPublishPushes(remote, branch, []string{state.tag}))
		return nil
	}

	// Everything that can refuse cheaply -- an unparseable version, a bump
	// git already has a tag for -- is read before the working tree is touched,
	// so a refusal costs the user nothing.
	var (
		header, prefixes []string
		current, next    string
		tags             []string
	)
	if isRevision {
		header, prefixes, current, err = committedVersion(repo, revisionPath)
		if err != nil {
			return err
		}
		next, err = bumpRevision(current)
		if err != nil {
			return err
		}
		tags = buildRevisionTags(next, prefixes)
	} else {
		header, prefixes, current, err = committedVersion(repo, versionPath)
		if err != nil {
			return err
		}
		next, err = bumpVersion(current, bump)
		if err != nil {
			return err
		}
		tags = buildTags(next, prefixes)
	}

	for _, t := range tags {
		if repo.TagExists(t) {
			return fmt.Errorf("tag %s already exists", t)
		}
	}

	intr := catchInterrupts()
	defer intr.stop()
	uncommitted, err := repo.DirtyTracked()
	if err != nil {
		return intr.or(err)
	}
	applyDirty, err := decideDirtyEntries(&r.cmdIO, "release", uncommitted)
	if err != nil {
		return intr.or(err)
	}

	fmt.Fprintf(r.out(), "Bumping %s -> %s\n", current, next)

	versionFile, bumped := versionPath, versionFileName
	var picks []versionMention
	if isRevision {
		versionFile, bumped = revisionPath, revisionFileName
	} else {
		mentions, err := scanVersionMentions(repo, root, current, uncommitted)
		if err != nil {
			return intr.or(err)
		}
		if intr.seen() {
			return ui.ErrCancelled
		}
		picks, err = pickVersionEdits(r.sel(), mentions, current)
		if err != nil {
			return err
		}
		if len(mentions) > 0 && len(picks) == 0 {
			fmt.Fprintln(r.out(), "  no mentions updated")
		}
	}

	if intr.seen() {
		return ui.ErrCancelled
	}
	// The last question is answered, so the working tree can change from here on.
	cleanup, err := applyDirty()
	if err != nil {
		return intr.or(err)
	}
	defer cleanup()
	if intr.seen() {
		return ui.ErrCancelled
	}
	backup, err := backUpRelease(repo, root, append(mentionPaths(picks), bumped))
	if err != nil {
		return err
	}
	undo := func(cause error) error { return backup.restore(intr.or(cause)) }

	editedPaths, err := applyVersionEdits(root, picks, current, next)
	if err != nil {
		return undo(err)
	}
	for _, p := range editedPaths {
		fmt.Fprintf(r.out(), "  updated %s\n", p)
		if err := repo.Add(filepath.Join(root, p)); err != nil {
			return undo(fmt.Errorf("git add %s: %w", p, err))
		}
	}
	if err := writeVersion(versionFile, header, next); err != nil {
		return undo(err)
	}
	if err := repo.Add(versionFile); err != nil {
		return undo(fmt.Errorf("git add %s: %w", bumped, err))
	}

	commitMsg := "release: " + tags[0]
	if err := repo.Commit(commitMsg); err != nil {
		return undo(err)
	}
	if intr.seen() {
		return undo(ui.ErrCancelled)
	}
	// Past the commit a failure leaves work behind, so say what landed and how
	// to drop it rather than reporting the tag error on its own.
	made := make([]string, 0, len(tags))
	for _, t := range tags {
		if err := repo.TagAnnotated(t, "release "+t); err != nil {
			if err := intr.or(err); errors.Is(err, ui.ErrCancelled) {
				return backup.restore(err, append(made, t)...)
			}
			fmt.Fprintf(r.err(), "%s the release commit is made%s. To undo:\n  %s\n",
				paint(ansiBoldYellow, "warning:"), taggedSuffix(made), undoRelease(made))
			return fmt.Errorf("tagging %s: %w", t, err)
		}
		made = append(made, t)
		if intr.seen() {
			return backup.restore(ui.ErrCancelled, made...)
		}
	}

	fmt.Fprintf(r.out(), "\nTagged %s. To publish:\n", strings.Join(tags, ", "))
	fmt.Fprintf(r.out(), "  %s\n", formatPublishPushes(remote, branch, tags))
	fmt.Fprintln(r.out(), "\nTo fully undo (drops the commit and the tag(s)):")
	fmt.Fprintf(r.out(), "  %s\n", undoRelease(tags))
	return nil
}

type releaseBackup struct {
	repo  git.Repo
	root  string
	head  string
	files map[string][]byte // by path from root
}

func backUpRelease(repo git.Repo, root string, paths []string) (releaseBackup, error) {
	b := releaseBackup{repo: repo, root: root, files: map[string][]byte{}}
	var err error
	if b.head, err = repo.GetCommitHash("HEAD"); err != nil {
		return b, fmt.Errorf("read HEAD: %w", err)
	}
	for _, p := range paths {
		if b.files[p], err = os.ReadFile(filepath.Join(root, p)); err != nil {
			return b, err
		}
	}
	return b, nil
}

// restore deletes the given tags that exist, drops the release commit if there is
// one, and puts the files back. It returns cause, or an error with both the cause
// and what couldn't be undone.
func (b releaseBackup) restore(cause error, tags ...string) error {
	var errs []error
	for _, t := range tags {
		if b.repo.TagExists(t) {
			_, _, err := b.repo.RunWrite("tag", "-d", t)
			errs = append(errs, err)
		}
	}
	// Look at HEAD, since a commit can land and still report a failure.
	head, err := b.repo.GetCommitHash("HEAD")
	if err == nil && head != b.head {
		err = b.repo.ResetKeep(b.head)
	}
	errs = append(errs, err)

	paths := slices.Sorted(maps.Keys(b.files))
	_, _, err = b.repo.RunWrite(append([]string{"reset", "-q", "--"}, paths...)...)
	errs = append(errs, err)
	for _, p := range paths {
		errs = append(errs, os.WriteFile(filepath.Join(b.root, p), b.files[p], 0o644))
	}
	if err := errors.Join(errs...); err != nil {
		// The cause isn't wrapped, since a cancel is never printed.
		return fmt.Errorf("%v, and undoing the release failed: %w\nHEAD was %s, and the files to put back are %s",
			cause, err, b.head, strings.Join(paths, ", "))
	}
	return cause
}

// undoRelease is the command that drops a release commit and the tags made on
// it. Printed on the way out either way: after a full release as the undo
// route, after a half-made one as the cleanup.
func undoRelease(tags []string) string {
	cmd := "git reset --keep HEAD~1"
	if len(tags) > 0 {
		cmd += " && git tag -d " + strings.Join(tags, " ")
	}
	return cmd
}

// taggedSuffix names the tags that did land, for the warning that has to
// describe a half-made release.
func taggedSuffix(made []string) string {
	if len(made) == 0 {
		return ""
	}
	return ", tagged " + strings.Join(made, ", ")
}

// maxTagsPerPush is github's ceiling: a single push carrying more than this
// many tags generates no `push` workflow events for any tag in it -- the
// trigger silently never fires. Split tag pushes to stay under.
const maxTagsPerPush = 3

// formatPublishPushes builds the chained `git push` command suggested for
// publishing a release: the branch first, then the tags split into pushes of
// at most maxTagsPerPush so the release workflow actually fires.
func formatPublishPushes(remote, branch string, tags []string) string {
	parts := []string{fmt.Sprintf("git push %s %s", remote, branch)}
	for i := 0; i < len(tags); i += maxTagsPerPush {
		end := min(i+maxTagsPerPush, len(tags))
		parts = append(parts, fmt.Sprintf("git push %s %s", remote, strings.Join(tags[i:end], " ")))
	}
	return strings.Join(parts, " && ")
}

// buildTags returns the list of tags to create: bare "v"+next first, then
// "<prefix>/v"+next for each prefix.
func buildTags(next string, prefixes []string) []string {
	tags := []string{"v" + next}
	for _, p := range prefixes {
		tags = append(tags, p+"/v"+next)
	}
	return tags
}

// buildRevisionTags returns tags for a revision release: bare next first
// (already "rN"), then "<prefix>/rN" for each prefix.
func buildRevisionTags(next string, prefixes []string) []string {
	tags := []string{next}
	for _, p := range prefixes {
		tags = append(tags, p+"/"+next)
	}
	return tags
}

func regularFileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func repoRoot(r git.Repo) (string, error) {
	out, _, err := r.Run("rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("find repo root: %w", err)
	}
	return out, nil
}

type releasedState struct {
	tag     string
	subject string
}

// alreadyReleased reports whether HEAD is a release commit whose tag is at HEAD.
// The commit must have subject "release: vX.Y.Z" and have its tag peel to HEAD.
// Touched files are not constrained -- the scanner offers any tracked text
// file for auto-bump, so a release commit can legitimately edit anything.
// Tag-at-HEAD is the strong signal: a stray "release: ..." subject won't
// also have its corresponding tag pointing to that commit.
func alreadyReleased(r git.Repo) (releasedState, bool) {
	subject, _, err := r.Run("log", "-1", "--format=%s")
	if err != nil {
		return releasedState{}, false
	}
	tag, ok := strings.CutPrefix(subject, "release: ")
	if !ok || (!strings.HasPrefix(tag, "v") && !strings.HasPrefix(tag, "r")) {
		return releasedState{}, false
	}

	tagSHA, _, err := r.Run("rev-parse", tag+"^{commit}")
	if err != nil {
		return releasedState{}, false
	}
	headSHA, _, err := r.Run("rev-parse", "HEAD")
	if err != nil {
		return releasedState{}, false
	}
	if tagSHA != headSHA {
		return releasedState{}, false
	}
	return releasedState{tag: tag, subject: subject}, true
}

// branchPushRemote returns the remote the given branch tracks. Falls back to
// the sole configured remote, then "origin", so the suggested push command
// stays useful even when the branch has no upstream yet.
func branchPushRemote(r git.Repo, branch string) string {
	if name, _ := r.GetBranchTrackingRemote(branch); name != "" {
		return name
	}
	if remotes, _ := r.GetRemotes(); len(remotes) == 1 {
		return remotes[0]
	}
	return "origin"
}

// readVersion reads a VERSION / REVISION file: `#`-prefixed lines are header
// (one of which may carry the `# tags:` directive), and the first non-comment
// non-blank line is the current version.
//
// There is deliberately no fall back to the latest tag when the file is
// missing: Execute already refuses to run without a VERSION or REVISION at the
// repo root, so the file is the single source of truth for what gets bumped.
func readVersion(path string) (header, prefixes []string, current string, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, "", err
	}
	return parseVersion(string(data), path)
}

// committedVersion reads the version file from HEAD, since that is what is left
// once uncommitted changes are stashed or discarded. A file that isn't committed
// yet is read from disk, or refused if there are changes to put away.
func committedVersion(repo git.Repo, path string) (header, prefixes []string, current string, err error) {
	data, _, err := repo.Run("show", "HEAD:"+filepath.Base(path))
	if err == nil {
		return parseVersion(data, path)
	}
	if tracked, err := repo.DirtyTracked(); err != nil || len(tracked) > 0 {
		return nil, nil, "", errors.Join(fmt.Errorf("%s is not committed yet; commit it before the release", filepath.Base(path)), err)
	}
	return readVersion(path)
}

func parseVersion(data, path string) (header, prefixes []string, current string, err error) {
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			header = append(header, line)
			if p, ok := parseTagsDirective(trimmed); ok {
				prefixes = p
			}
			continue
		}
		if current == "" {
			current = trimmed
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, "", err
	}
	if current == "" {
		return nil, nil, "", fmt.Errorf("%s contains no version line", path)
	}
	return header, prefixes, current, nil
}

// parseTagsDirective parses a header line like "# tags: go rust python" and
// returns the prefix list. Comma- and space-separated values are accepted.
// Returns ok=false if the line is not a tags directive.
func parseTagsDirective(line string) (prefixes []string, ok bool) {
	rest := strings.TrimSpace(strings.TrimPrefix(line, "#"))
	rest, ok = strings.CutPrefix(rest, "tags:")
	if !ok {
		return nil, false
	}
	prefixes = append(prefixes, strings.FieldsFunc(rest, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})...)
	return prefixes, true
}

func writeVersion(path string, header []string, version string) error {
	var b strings.Builder
	for _, line := range header {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString(version)
	b.WriteByte('\n')
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

type semver struct{ major, minor, patch int }

func parseSemver(s string) (semver, error) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, fmt.Errorf("version %q is not in major.minor.patch form", s)
	}
	labels := [3]string{"major", "minor", "patch"}
	var nums [3]int
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil {
			return semver{}, fmt.Errorf("parse %s in %q: %w", labels[i], s, err)
		}
		nums[i] = n
	}
	return semver{nums[0], nums[1], nums[2]}, nil
}

// parseRevision parses "rN" -> N. N must be a non-negative integer.
func parseRevision(s string) (int, error) {
	rest, ok := strings.CutPrefix(s, "r")
	if !ok {
		return 0, fmt.Errorf("revision %q must start with 'r'", s)
	}
	n, err := strconv.Atoi(rest)
	if err != nil {
		return 0, fmt.Errorf("parse revision %q: %w", s, err)
	}
	if n < 0 {
		return 0, fmt.Errorf("revision %q must be non-negative", s)
	}
	return n, nil
}

func bumpRevision(current string) (string, error) {
	n, err := parseRevision(current)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("r%d", n+1), nil
}

func bumpVersion(current, bump string) (string, error) {
	v, err := parseSemver(current)
	if err != nil {
		return "", err
	}
	switch bump {
	case "patch":
		v.patch++
	case "minor":
		v.minor++
		v.patch = 0
	case "major":
		v.major++
		v.minor = 0
		v.patch = 0
	default:
		return "", fmt.Errorf("unknown bump %q", bump)
	}
	return fmt.Sprintf("%d.%d.%d", v.major, v.minor, v.patch), nil
}
