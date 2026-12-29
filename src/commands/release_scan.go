package commands

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/lczyk/gitgum/internal/git"
	"github.com/lczyk/gitgum/internal/ui"
)

// versionMention is a single line in a tracked file that references the
// current project version. The release command offers these in a multi-select
// picker so the user can choose which ones to auto-update.
type versionMention struct {
	path string // relative to repo root
	line int
	text string
}

// scanFileMaxBytes is the per-file size cap. Files larger than this are
// skipped -- generated lockfiles, vendored bundles, etc. shouldn't usually
// be scanned and would slow the picker. 4 MiB covers all realistic
// hand-edited manifests + medium lockfiles.
const scanFileMaxBytes = 4 << 20

// binaryProbeBytes is how much of a file's head we sniff to decide whether
// it's binary. Any null byte in this window means binary -> skip.
const binaryProbeBytes = 8192

// lineMentionsVersion is the single line-context rule: line contains both
// the word "version" (case-insensitive) and a boundaried occurrence of the
// version string. Wide enough to cover python `__version__`, go
// `const version =`, yaml `version:`, json `"version":`, autotools
// `PYTHON_VERSION`, and arbitrary comments / docstrings; narrow enough that
// random version-like numbers in unrelated lines don't flood the picker.
//
// The remaining false positives (changelog entries, comments mentioning a
// past version) are filtered by the user via the multi-select picker.
func lineMentionsVersion(line, version string) bool {
	if !containsVersionToken(line, version) {
		return false
	}
	return strings.Contains(strings.ToLower(line), "version")
}

// scanVersionMentions returns the lines of committed text files that contain both
// the current version (with digit/dot boundary) and the word "version"
// (case-insensitive). The VERSION file itself is skipped -- it's handled by the
// bumper directly. Files with uncommitted changes are read from HEAD, since that
// is what is left once those changes are stashed or discarded.
func scanVersionMentions(r git.Repo, root, current string, uncommitted []git.Entry) ([]versionMention, error) {
	out, _, err := r.RunRaw("ls-tree", "-r", "-z", "--full-tree", "HEAD")
	if err != nil {
		return nil, fmt.Errorf("git ls-tree: %w", err)
	}
	changed := make(map[string]bool, len(uncommitted))
	for _, e := range uncommitted {
		changed[e.Path] = true
		changed[e.RenamedFrom] = true
	}
	var mentions []versionMention
	for entry := range strings.SplitSeq(out, "\x00") {
		meta, rel, _ := strings.Cut(entry, "\t") // <mode> <type> <hash>
		if !strings.HasPrefix(meta, "100") || rel == versionFileName {
			continue // mode 100644 or 100755 is a regular file
		}
		if !changed[rel] {
			if ms, err := scanFileForVersion(filepath.Join(root, rel), rel, current); err == nil {
				mentions = append(mentions, ms...)
			}
			continue
		}
		data, _, err := r.RunRaw("cat-file", "blob", meta[strings.LastIndexByte(meta, ' ')+1:])
		if err != nil {
			return nil, fmt.Errorf("read %s from HEAD: %w", rel, err)
		}
		mentions = append(mentions, scanTextForVersion([]byte(data), rel, current)...)
	}
	return mentions, nil
}

// scanFileForVersion returns version-mention lines in absPath. Files that aren't
// regular, are too large or look binary return (nil, nil) -- a soft skip, not an
// error.
func scanFileForVersion(absPath, relPath, current string) ([]versionMention, error) {
	info, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > scanFileMaxBytes {
		return nil, nil
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil, err
	}
	return scanTextForVersion(data, relPath, current), nil
}

// scanTextForVersion returns the version-mention lines of data, or none if it is
// too large or looks binary.
func scanTextForVersion(data []byte, relPath, current string) []versionMention {
	if len(data) > scanFileMaxBytes || bytes.IndexByte(data[:min(len(data), binaryProbeBytes)], 0) >= 0 {
		return nil
	}
	var out []versionMention
	n := 0
	for line := range strings.SplitSeq(string(data), "\n") {
		n++
		if lineMentionsVersion(line, current) {
			out = append(out, versionMention{path: relPath, line: n, text: strings.TrimSpace(line)})
		}
	}
	return out
}

func containsVersionToken(line, version string) bool {
	return versionTokenIndex(line, version, 0) != -1
}

// versionTokenIndex returns the index of the first occurrence of version in line,
// at or after from, that has no digit or dot next to it, or -1 if there is none.
func versionTokenIndex(line, version string, from int) int {
	for {
		idx := strings.Index(line[from:], version)
		if idx == -1 {
			return -1
		}
		start := from + idx
		end := start + len(version)
		leftOK := start == 0 || !isVersionTokenChar(line[start-1])
		rightOK := end == len(line) || !isVersionTokenChar(line[end])
		if leftOK && rightOK {
			return start
		}
		from = start + 1
	}
}

func replaceVersionToken(line, current, next string) string {
	var b strings.Builder
	at := 0
	for i := versionTokenIndex(line, current, 0); i != -1; i = versionTokenIndex(line, current, at) {
		b.WriteString(line[at:i])
		b.WriteString(next)
		at = i + len(current)
	}
	return b.String() + line[at:]
}

func isVersionTokenChar(b byte) bool {
	return (b >= '0' && b <= '9') || b == '.'
}

// pickVersionEdits asks the user which mentions (if any) the release should
// auto-update via plain string replace. Returns the chosen mentions, or nil
// if they were skipped with Esc or nothing matched. Ctrl-C and Ctrl-D return an
// error, so that the release is cancelled.
func pickVersionEdits(sel ui.Selector, mentions []versionMention, current string) ([]versionMention, error) {
	if len(mentions) == 0 {
		return nil, nil
	}
	options := make([]string, len(mentions))
	byOption := make(map[string]versionMention, len(mentions))
	for i, m := range mentions {
		opt := fmt.Sprintf("%s:%d  %s", m.path, m.line, m.text)
		options[i] = opt
		byOption[opt] = m
	}
	prompt := fmt.Sprintf(
		"update %s in %d line(s)? Tab marks, Esc skips, Ctrl-C cancels",
		current, len(mentions),
	)
	selected, err := sel.MultiSelect(prompt, options)
	if err != nil {
		if errors.Is(err, ui.ErrCancelled) && !errors.Is(err, ui.ErrInterrupted) {
			return nil, nil
		}
		return nil, err
	}
	picks := make([]versionMention, 0, len(selected))
	for _, s := range selected {
		if m, ok := byOption[s]; ok {
			picks = append(picks, m)
		}
	}
	return picks, nil
}

// applyVersionEdits rewrites the picked lines in each file, replacing every
// occurrence of `current` with `next` on those lines. No language-specific
// parsing -- pure string replace. Returns the relative paths of files that
// were modified, in stable order.
func applyVersionEdits(root string, picks []versionMention, current, next string) ([]string, error) {
	if len(picks) == 0 {
		return nil, nil
	}
	// group picks by file
	byPath := make(map[string][]int)
	for _, p := range picks {
		byPath[p.path] = append(byPath[p.path], p.line)
	}
	paths := make([]string, 0, len(byPath))
	for p := range byPath {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	for _, rel := range paths {
		if err := rewriteLines(filepath.Join(root, rel), byPath[rel], current, next); err != nil {
			return nil, fmt.Errorf("update %s: %w", rel, err)
		}
	}
	return paths, nil
}

func mentionPaths(mentions []versionMention) []string {
	var paths []string
	for _, m := range mentions {
		paths = append(paths, m.path)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// rewriteLines reads absPath, replaces `current` with `next` on every line
// whose 1-based line number is in lineNums, and writes the file back. The
// file's trailing-newline state is preserved. Other lines are untouched.
func rewriteLines(absPath string, lineNums []int, current, next string) error {
	data, err := os.ReadFile(absPath)
	if err != nil {
		return err
	}
	hasTrailingNL := len(data) > 0 && data[len(data)-1] == '\n'
	body := string(data)
	if hasTrailingNL {
		body = body[:len(body)-1]
	}
	lines := strings.Split(body, "\n")
	pick := make(map[int]bool, len(lineNums))
	for _, n := range lineNums {
		pick[n] = true
	}
	for i := range lines {
		if pick[i+1] {
			lines[i] = replaceVersionToken(lines[i], current, next)
		}
	}
	out := strings.Join(lines, "\n")
	if hasTrailingNL {
		out += "\n"
	}
	return os.WriteFile(absPath, []byte(out), 0o644)
}
