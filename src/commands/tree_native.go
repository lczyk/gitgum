package commands

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/lczyk/gitgum/src/graph"
)

func (t *TreeCommand) renderNative(w io.Writer, sinceArg string, maxCount int) error {
	r := t.repo()

	gitArgs := logArgs("--all", "--date-order")
	if sinceArg != "" {
		gitArgs = append(gitArgs, "--since", sinceArg)
	}
	if maxCount > 0 {
		gitArgs = append(gitArgs, fmt.Sprintf("-%d", maxCount))
	}

	stdout, _, runErr := r.Run(gitArgs...)
	if runErr != nil {
		return fmt.Errorf("git log: %w", runErr)
	}

	// --since is a global commit-date filter, so it can drop HEAD itself (and
	// the commits linking it to its in-window descendants) when the checked-out
	// commit predates the window (e.g. detached onto an old commit). That leaves
	// head-float with nothing to anchor on. Splice those lines back in so HEAD
	// stays in the graph, connected, and can sink to the bottom.
	if !t.NoHeadFloat {
		if extra := t.headFloatLines(nodeIDs(stdout)); len(extra) > 0 {
			stdout = strings.Join(extra, "\n") + "\n" + stdout
		}
	}

	useColor := colorEnabled()
	nodes := parseNativeCommits(stdout, useColor, !t.NoHeadFloat)
	if len(nodes) == 0 {
		return nil
	}

	// Reverse is a layout concern, not a text one: the graph knows which
	// characters are edges, a pass over rendered lines would have to guess.
	lr := graph.Layout(nodes, graph.Opt{Reverse: t.Reverse})

	st := graph.Style{}
	if useColor {
		st = graph.Style{LinePrefix: ansiRed, LineSuffix: ansiReset}
	}

	for _, line := range graph.Render(lr, st) {
		fmt.Fprintln(w, line)
	}
	return nil
}

// logFormat is the null-delimited plumbing format shared by renderNative's main
// query and the head-float splice, so spliced lines parse identically. Hash,
// decorations and subject each get a field of their own: packed into one, a
// subject like "(wip) x" is indistinguishable from a decoration list. The
// subject goes last so nothing after it depends on what it contains.
//
// %ct (committer date) not %at (author date): git's --date-order sorts by
// committer date, and the layout engine's row ordering must match it or an
// open (never-merged) side branch whose author date predates the trunk tip
// gets sorted to the bottom, detached from its fork point.
const logFormat = "--format=%H %P%x00%ct%x00%h%x00%D%x00%s"

// logArgs starts a `git log` in logFormat. --decorate=full makes %D spell out
// refs/heads/, refs/remotes/ and refs/tags/, which is the only way to tell a
// local branch named "feat/x" from a remote-tracking one.
func logArgs(rest ...string) []string {
	return append([]string{"log", "--decorate=full", logFormat}, rest...)
}

// nodeIDs extracts the %H node id (leading field) from each line of git-log
// output, ignoring blanks. Only the leading field counts: the same hash also
// appears in the %P parent fields of a commit's children, and those are not
// nodes in the window.
func nodeIDs(raw string) []string {
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	ids := make([]string, 0, len(lines))
	for _, ln := range lines {
		if ln == "" {
			continue
		}
		if id, _, ok := strings.Cut(ln, " "); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// bridgeRangesPerCall bounds how many `HEAD..<sha>` ranges ride on one `git
// log`. Unbatched it is one per in-window commit, which a wide window pushes
// past the exec limit -- "argument list too long", i.e. no graph at all. git
// dedups within a walk but not across them, so callers dedup the batches.
const bridgeRangesPerCall = 256

// headFloatLines returns extra git-log lines to splice into the main output so
// the checked-out commit (HEAD) and the commits bridging it to its in-window
// descendants stay visible -- --since can filter HEAD and that connecting chain
// out. windowIDs are the %H node ids already present in raw. Returns nil when
// HEAD is already shown (the common in-window case) or on lookup failure.
func (t *TreeCommand) headFloatLines(windowIDs []string) []string {
	r := t.repo()
	idOut, _, err := r.Run("rev-parse", "HEAD")
	if err != nil {
		return nil
	}
	headID := strings.TrimSpace(idOut)
	if headID == "" {
		return nil
	}
	seen := make(map[string]bool, len(windowIDs))
	for _, id := range windowIDs {
		seen[id] = true
	}
	if seen[headID] {
		return nil
	}

	var lines []string
	// HEAD itself: the A..B bridge ranges below exclude A, so they never yield
	// HEAD -- fetch it as its own single-rev line.
	if out, _, err := r.Run(logArgs("-1", headID)...); err == nil {
		if line := strings.TrimRight(out, "\n"); line != "" {
			lines = append(lines, line)
			seen[headID] = true
		}
	}

	// Bridge: commits on the ancestry path from HEAD (exclusive) up to each
	// in-window node. --ancestry-path trims each HEAD..id range to the commits
	// actually linking the two.
	for batch := range slices.Chunk(windowIDs, bridgeRangesPerCall) {
		args := logArgs("--ancestry-path")
		for _, id := range batch {
			args = append(args, headID+".."+id)
		}
		out, _, err := r.Run(args...)
		if err != nil {
			continue
		}
		for ln := range strings.SplitSeq(strings.TrimRight(out, "\n"), "\n") {
			if ln == "" {
				continue
			}
			id, _, ok := strings.Cut(ln, " ")
			if !ok || seen[id] {
				continue
			}
			seen[id] = true
			lines = append(lines, ln)
		}
	}
	return lines
}

// parseNativeCommits turns logFormat output into graph nodes, one per line:
// "<hash> <parents>\x00<epoch>\x00<short hash>\x00<decorations>\x00<subject>".
// Lines that don't have all five fields are skipped.
//
// floatHead controls whether the checked-out commit (HEAD decoration) gets
// Node.Float set, sinking it and its descendants to the bottom of the layout.
func parseNativeCommits(raw string, useColor, floatHead bool) []graph.Node {
	lines := strings.Split(raw, "\n")
	nodes := make([]graph.Node, 0, len(lines))
	for _, line := range lines {
		seg := strings.SplitN(line, "\x00", 5)
		if len(seg) != 5 {
			continue
		}
		topo := strings.Fields(seg[0])
		if len(topo) == 0 {
			continue
		}
		epoch, _ := strconv.ParseInt(seg[1], 10, 64)
		var decos []string
		if seg[3] != "" {
			decos = strings.Split(seg[3], ", ")
		}
		nodes = append(nodes, graph.Node{
			ID:      topo[0],
			Label:   formatLabel(seg[2], decos, seg[4], useColor),
			Parents: topo[1:],
			Epoch:   epoch,
			Float:   floatHead && hasHead(decos),
		})
	}
	return nodes
}

// hasHead reports whether a %D decoration list marks the checked-out commit,
// in either the attached ("HEAD -> refs/heads/main") or the detached ("HEAD")
// form.
func hasHead(decos []string) bool {
	for _, d := range decos {
		if d == "HEAD" || strings.HasPrefix(d, "HEAD -> ") {
			return true
		}
	}
	return false
}

// formatLabel lays a commit out as "<hash> (<refs>) <subject>", the shape of
// `git log --oneline --decorate`, leaving out whichever of the last two is
// empty. decos are %D entries under --decorate=full. With color the hash is
// yellow, each ref takes git's color.decorate default and the subject goes
// through colorCommitSubject.
func formatLabel(hash string, decos []string, subject string, color bool) string {
	var b strings.Builder
	put := func(code, s string) {
		if color && code != "" {
			b.WriteString(code + s + ansiReset)
		} else {
			b.WriteString(s)
		}
	}

	put(ansiYellow, hash)
	var tags []string
	if len(decos) > 0 {
		b.WriteByte(' ')
		put(ansiBoldYellow, "(")
		for i, d := range decos {
			if i > 0 {
				put(ansiBoldYellow, ", ")
			}
			if branch, ok := strings.CutPrefix(d, "HEAD -> "); ok {
				put(ansiBoldCyan, "HEAD")
				put(ansiBoldYellow, " -> ")
				d = branch
			}
			if tag, ok := strings.CutPrefix(d, "tag: "); ok {
				name, code := shortRef(tag)
				tags = append(tags, name)
				put(code, "tag: "+name)
				continue
			}
			name, code := shortRef(d)
			put(code, name)
		}
		put(ansiBoldYellow, ")")
	}
	if subject != "" {
		b.WriteByte(' ')
		if color {
			subject = colorCommitSubject(subject, tags)
		}
		b.WriteString(subject)
	}
	return b.String()
}

// shortRef strips the namespace git's short decoration style strips and names
// the color.decorate default for that namespace. Anything else -- a ref outside
// the three namespaces, "grafted" -- is returned whole and unpainted.
func shortRef(full string) (name, code string) {
	if full == "HEAD" {
		return full, ansiBoldCyan
	}
	if name, ok := strings.CutPrefix(full, "refs/heads/"); ok {
		return name, ansiBoldGreen
	}
	if name, ok := strings.CutPrefix(full, "refs/remotes/"); ok {
		return name, ansiBoldRed
	}
	if name, ok := strings.CutPrefix(full, "refs/tags/"); ok {
		return name, ansiBoldYellow
	}
	if full == "refs/stash" {
		return full, ansiBoldMagenta
	}
	return full, ""
}

const (
	ansiBoldBlue          = "\033[1;34m"
	ansiBoldCyan          = "\033[1;36m"
	ansiBoldGreen         = "\033[1;32m"
	ansiBoldMagenta       = "\033[1;35m"
	ansiBoldBrightMagenta = "\033[1;95m"
	ansiBoldRed           = "\033[1;31m"
	ansiBoldYellow        = "\033[1;33m"
)
