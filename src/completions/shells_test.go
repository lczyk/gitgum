package completions_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	"github.com/lczyk/gitgum/src/commands"
	"github.com/lczyk/gitgum/src/completions"
)

// These tests run the scripts in the shells they are for: a syntax check, and
// then the shell's own completion machinery asked what it offers for a
// command line. A shell that is not installed skips its tests.

// shellSpec describes how to invoke a shell to run a syntax check on a
// rendered completion script.
type shellSpec struct {
	template  string // render shell key
	bin       string // executable name
	checkArgs func(file string) []string
}

var shells = []shellSpec{
	{template: "bash", bin: "bash", checkArgs: func(f string) []string { return []string{"-n", f} }},
	{template: "zsh", bin: "zsh", checkArgs: func(f string) []string { return []string{"-n", f} }},
	{template: "fish", bin: "fish", checkArgs: func(f string) []string { return []string{"-n", f} }},
	{template: "nu", bin: "nu", checkArgs: func(f string) []string { return []string{"-c", "source " + f} }},
}

// binSpec describes one binary's completion surface: how to render it, the
// bash entry-point function (for driving it directly), and what completing
// should offer.
type binSpec struct {
	cmdName string
	render  func(shell, cmd string) (string, error)
	bashFn  string
	cases   []completionCase
	nuHelp  []nuHelpCase
}

// completionCase drives a shell's completer: words is the token sequence
// after the command name (last token = partial being completed). The offers
// must include every want and none of absent.
type completionCase struct {
	name   string
	words  []string
	want   []string
	absent []string
}

// nuHelpCase checks the signature nu has for a command (sub is empty for the
// binary itself), through the text of `help`.
type nuHelpCase struct {
	sub  string
	want []string
}

// awkward is text that every shell's quoting gets a chance to mangle.
const awkward = `it's "quoted" [x]: a\b $HOME ` + "`cmd`" + ` (50%) done`

// awkwardSpec has a description full of shell syntax on everything that takes
// one, and a flag and argument of every kind.
var awkwardSpec = completions.Spec{Commands: []completions.Command{
	{
		Name: "run", Aliases: []string{"r", "go"}, Description: awkward,
		Flags: []completions.Flag{
			{Short: "f", Long: "force", Description: awkward},
			{Short: "n", Long: "count", Description: awkward, Value: completions.RequiredValue, Integer: true},
			{Long: "name", Description: awkward, Value: completions.RequiredValue},
			{Short: "w", Long: "watch", Description: awkward, Value: completions.OptionalValue},
			{Short: "q", Description: "short only"},
		},
		Args: []completions.Arg{
			{Name: "LEVEL", Description: awkward, Choices: []completions.Choice{
				{Name: "low", Description: awkward},
				{Name: "high", Description: "Fully"},
			}},
			{Name: "[REMOTE/]NUMBER", Description: awkward, Optional: true},
		},
	},
	{Name: "bare-cmd", Description: "Nothing to it"},
}}

var bins = []binSpec{
	{
		cmdName: "gitgum",
		render: func(shell, cmd string) (string, error) {
			return completions.Render(shell, cmd, commands.CompletionSpec())
		},
		bashFn: "_gitgum_completion",
		cases: []completionCase{
			{"top-level", []string{""},
				[]string{"clone", "switch", "branch", "checkout-pr", "add-remote", "completion", "status", "push", "pull", "clean", "delete", "empty", "release", "tree", "diff", "doctor"},
				[]string{"replay-list", "worktree-switch"}},
			{"top-level prefix", []string{"st"}, []string{"status"}, []string{"switch", "tree"}},
			{"clone flags", []string{"clone", "--"}, []string{"--depth", "--help"}, nil},
			{"tree flags", []string{"tree", "--"}, []string{"--max-count", "--reverse", "--watch", "--help"}, []string{"--since", "--all", "--follow", "--no-head-float"}},
			{"tree alias flags", []string{"t", "--"}, []string{"--max-count", "--reverse", "--watch"}, nil},
			{"tree short flags", []string{"tree", "-"}, []string{"-n", "-r", "-w", "-h"}, nil},
			{"diff levels", []string{"diff", ""}, []string{"work", "index", "untracked", "head"}, nil},
			{"diff alias levels", []string{"d", ""}, []string{"work", "index", "untracked", "head"}, nil},
			{"diff flags", []string{"diff", "--"}, []string{"--watch"}, []string{"--mode"}},
			{"clean flags", []string{"clean", "--"}, []string{"--ignored", "--yes"}, []string{"--changes", "--untracked", "--all"}},
			{"status flags", []string{"status", "--"}, []string{"--all", "--flat", "--watch"}, nil},
			{"status sections", []string{"status", ""}, []string{"branch", "remote", "worktree", "changes", "head"}, []string{"all"}},
			{"status alias sections", []string{"s", ""}, []string{"branch", "remote", "worktree", "changes", "head"}, nil},
			{"status section prefix", []string{"s", "w"}, []string{"worktree"}, []string{"branch", "head"}},
			{"switch alias flags", []string{"sw", "--"}, []string{"--help"}, nil},
			{"branch alias flags", []string{"b", "--"}, []string{"--help"}, nil},
			{"push alias flags", []string{"p", "--"}, []string{"--help"}, nil},
			{"completion shells", []string{"completion", ""}, []string{"bash", "fish", "zsh", "nu"}, nil},
			{"release bumps", []string{"release", ""}, []string{"patch", "minor", "major"}, nil},
			{"release flags", []string{"release", "--"}, []string{"--force"}, nil},
		},
		nuHelp: []nuHelpCase{
			{"", []string{"--help", "--version"}},
			{"tree", []string{"--max-count", "-n", "--reverse", "--watch", "-w"}},
			{"t", []string{"--max-count", "--watch"}},
			{"status", []string{"sections", "--all", "--flat", "--watch"}},
			{"d", []string{"level", "--watch"}},
			{"clone", []string{"url", "dir", "--depth"}},
			{"checkout-pr", []string{"remote_number"}},
		},
	},
	{
		cmdName: "fx",
		render: func(shell, cmd string) (string, error) {
			return completions.Render(shell, cmd, awkwardSpec)
		},
		bashFn: "_gitgum_completion",
		cases: []completionCase{
			{"top-level", []string{""}, []string{"run", "bare-cmd"}, nil},
			{"flags", []string{"run", "--"}, []string{"--force", "--count", "--name", "--watch", "--help"}, nil},
			{"short flags", []string{"run", "-"}, []string{"-f", "-n", "-w", "-q", "-h"}, nil},
			{"first alias", []string{"r", "--"}, []string{"--force", "--count"}, nil},
			{"second alias", []string{"go", "--"}, []string{"--force", "--count"}, nil},
			{"choices", []string{"run", ""}, []string{"low", "high"}, nil},
			{"choices under an alias", []string{"go", "h"}, []string{"high"}, []string{"low"}},
			{"a command with nothing of its own", []string{"bare-cmd", "--"}, []string{"--help"}, []string{"--force"}},
		},
		nuHelp: []nuHelpCase{
			{"run", []string{"level", "remote_number", "--force", "-f", "--count", "--name", "--watch", "-q", awkward}},
			{"go", []string{"--force", "--count"}},
			{"bare-cmd", []string{"--help"}},
		},
	},
	{
		cmdName: "ff",
		render:  completions.RenderFuzzyfinder,
		bashFn:  "_ff_completion",
		cases: []completionCase{
			{"flags", []string{"-"}, []string{"--multi", "--query", "--prompt", "--header", "--select-1", "--fast", "--print-query", "--reverse", "--height", "--mouse", "--completion"}, nil},
			{"completion shells", []string{"--completion", ""}, []string{"bash", "fish", "zsh", "nu"}, nil},
		},
		nuHelp: []nuHelpCase{{"", []string{"multi", "query", "completion"}}},
	},
}

// lookupShell finds a shell and logs its version, or skips the test.
func lookupShell(t *testing.T, bin string) string {
	t.Helper()
	path, err := exec.LookPath(bin)
	if err != nil {
		t.Skipf("%s not installed", bin)
	}
	versionOut, _ := exec.Command(path, "--version").CombinedOutput()
	t.Logf("%s: %s", path, strings.TrimSpace(strings.SplitN(string(versionOut), "\n", 2)[0]))
	return path
}

func renderToTemp(t *testing.T, b binSpec, shell string) string {
	t.Helper()
	rendered, err := b.render(shell, b.cmdName)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), b.cmdName+"."+shell)
	require.NoError(t, os.WriteFile(file, []byte(rendered), 0o644))
	return file
}

// offers splits a completer's output into the candidates it listed: the
// first tab- or space-separated field of each line.
func offers(out string) map[string]bool {
	got := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if fields := strings.Fields(line); len(fields) > 0 {
			got[fields[0]] = true
		}
	}
	return got
}

func checkOffers(t *testing.T, tc completionCase, out string) {
	t.Helper()
	got := offers(out)
	for _, want := range tc.want {
		assert.That(t, got[want], "%q not offered; output:\n%s", want, out)
	}
	for _, absent := range tc.absent {
		assert.That(t, !got[absent], "%q offered; output:\n%s", absent, out)
	}
}

// TestShellSyntax: every (binary, shell) script parses cleanly.
func TestShellSyntax(t *testing.T) {
	for _, s := range shells {
		for _, b := range bins {
			t.Run(b.cmdName+"/"+s.template, func(t *testing.T) {
				path := lookupShell(t, s.bin)
				out, err := exec.Command(path, s.checkArgs(renderToTemp(t, b, s.template))...).CombinedOutput()
				require.NoError(t, err, "syntax check failed: output:\n%s", out)
			})
		}
	}
}

func bashQuote(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}

// TestBashCompletion: drives each binary's bash completion function with
// synthesized COMP_WORDS / COMP_CWORD per scenario, and reads COMPREPLY.
func TestBashCompletion(t *testing.T) {
	bash := lookupShell(t, "bash")
	for _, b := range bins {
		file := renderToTemp(t, b, "bash")
		for _, tc := range b.cases {
			t.Run(b.cmdName+"/"+tc.name, func(t *testing.T) {
				full := append([]string{b.cmdName}, tc.words...)
				cwIdx := len(full) - 1
				cur := full[cwIdx]
				prev := full[cwIdx-1]

				var arr strings.Builder
				for _, w := range full {
					arr.WriteString(bashQuote(w))
					arr.WriteByte(' ')
				}
				script := fmt.Sprintf(
					"source %s\nCOMP_WORDS=(%s)\nCOMP_CWORD=%d\n%s %s %s %s\nprintf '%%s\\n' \"${COMPREPLY[@]}\"\n",
					bashQuote(file), arr.String(), cwIdx, b.bashFn,
					bashQuote(b.cmdName), bashQuote(cur), bashQuote(prev),
				)
				out, err := exec.Command(bash, "-c", script).CombinedOutput()
				require.NoError(t, err, "bash completion: output:\n%s", out)
				checkOffers(t, tc, string(out))
			})
		}
	}
}

// TestFishCompletion: uses fish's `complete -C` per scenario.
func TestFishCompletion(t *testing.T) {
	fish := lookupShell(t, "fish")
	for _, b := range bins {
		file := renderToTemp(t, b, "fish")
		for _, tc := range b.cases {
			t.Run(b.cmdName+"/"+tc.name, func(t *testing.T) {
				cmdline := b.cmdName + " " + strings.Join(tc.words, " ")
				script := fmt.Sprintf("source %q; complete -C %q", file, cmdline)
				out, err := exec.Command(fish, "-c", script).CombinedOutput()
				require.NoError(t, err, "fish completion: output:\n%s", out)
				checkOffers(t, tc, string(out))
			})
		}
	}
}

// fish prints each candidate with its description, which shows whether the
// quoting kept the text whole.
func TestFishCompletion_DescriptionsSurviveQuoting(t *testing.T) {
	fish := lookupShell(t, "fish")
	b := bins[1]
	file := renderToTemp(t, b, "fish")
	for _, cmdline := range []string{"fx ", "fx run --", "fx run "} {
		out, err := exec.Command(fish, "-c", fmt.Sprintf("source %q; complete -C %q", file, cmdline)).CombinedOutput()
		require.NoError(t, err, "fish completion: output:\n%s", out)
		assert.ContainsString(t, string(out), awkward, cmdline)
	}
}

// TestZshCompletion asks a real zsh what it would list. See
// testdata/zsh_capture.zsh for how.
func TestZshCompletion(t *testing.T) {
	zsh := lookupShell(t, "zsh")
	if err := exec.Command(zsh, "-f", "-c", "zmodload zsh/zpty").Run(); err != nil {
		t.Skip("zsh has no zpty module")
	}
	capture, err := filepath.Abs(filepath.Join("testdata", "zsh_capture.zsh"))
	require.NoError(t, err)
	setup, err := filepath.Abs(filepath.Join("testdata", "zsh_capture_setup.zsh"))
	require.NoError(t, err)

	for _, b := range bins {
		file := renderToTemp(t, b, "zsh")
		for _, tc := range b.cases {
			t.Run(b.cmdName+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				cmdline := b.cmdName + " " + strings.Join(tc.words, " ")
				out, err := exec.CommandContext(ctx, zsh, "-f", capture, setup, file, cmdline).CombinedOutput()
				require.NoError(t, err, "zsh completion of %q: output:\n%s", cmdline, out)
				checkOffers(t, tc, string(out))
			})
		}
	}
}

// TestNuCompletion: nu completes from the signatures a script declares, and
// its completion engine is not invocable from a script, so this reads the
// signatures back through `help`.
func TestNuCompletion(t *testing.T) {
	nu := lookupShell(t, "nu")
	for _, b := range bins {
		file := renderToTemp(t, b, "nu")
		for _, tc := range b.nuHelp {
			name := strings.TrimSpace(b.cmdName + " " + tc.sub)
			t.Run(name, func(t *testing.T) {
				out, err := exec.Command(nu, "-c", fmt.Sprintf("source %s; help %q", file, name)).CombinedOutput()
				require.NoError(t, err, "nu help %s: output:\n%s", name, out)
				for _, want := range tc.want {
					assert.ContainsString(t, string(out), want)
				}
			})
		}
	}
}

// An extern is also an argument check, which nu runs before the binary sees
// anything: a signature that is too strict makes nu refuse a valid call.
// nu hands a declared flag on under its long name.
func TestNuCompletion_AcceptsWhatTheBinaryAccepts(t *testing.T) {
	nu := lookupShell(t, "nu")
	dir := t.TempDir()
	shim := filepath.Join(dir, "gitgum")
	require.NoError(t, os.WriteFile(shim, []byte("#!/bin/sh\necho \"ran: $*\"\n"), 0o755))
	file := renderToTemp(t, bins[0], "nu")

	for args, wantRan := range map[string]string{
		"status -w":               "status --watch",
		"status -w5":              "status -w5",
		"status b,r -w":           "status b,r --watch",
		"tree -n 5":               "tree --max-count 5",
		"tree -n -1":              "tree --max-count -1",
		"t -r":                    "t --reverse",
		"d head -w":               "d head --watch",
		"push origin":             "push origin",
		"clone a/b dir --depth 1": "clone a/b dir --depth 1",
	} {
		t.Run(args, func(t *testing.T) {
			cmd := exec.Command(nu, "-c", fmt.Sprintf("source %s; gitgum %s", file, args))
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "nu refused %q: output:\n%s", args, out)
			assert.Equal(t, strings.TrimSpace(string(out)), "ran: "+wantRan)
		})
	}
}
