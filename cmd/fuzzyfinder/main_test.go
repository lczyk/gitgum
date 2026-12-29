package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
	ff "github.com/lczyk/gitgum/src/fuzzyfinder"
)

func TestParseFlags(t *testing.T) {
	cfg, err := parseFlags([]string{"-m", "-q", "foo", "--prompt", "$ ", "--header", "h", "-1"}, &bytes.Buffer{})
	require.NoError(t, err)
	assert.That(t, cfg.opt.Multi)
	assert.Equal(t, cfg.opt.Query, "foo")
	assert.Equal(t, cfg.opt.Prompt, "$ ")
	assert.Equal(t, cfg.opt.Header, "h")
	assert.That(t, cfg.opt.SelectOne)
}

func TestParseFlags_DefaultPrompt(t *testing.T) {
	cfg, err := parseFlags(nil, &bytes.Buffer{})
	require.NoError(t, err)
	assert.Equal(t, cfg.opt.Prompt, "> ")
}

func TestParseFlags_BadFlag(t *testing.T) {
	_, err := parseFlags([]string{"--no-such-flag"}, &bytes.Buffer{})
	assert.Error(t, err, assert.AnyError)
}

func TestStreamItems(t *testing.T) {
	src := ff.NewFeed()
	err := streamItems(context.Background(), strings.NewReader("a\nb\r\n\nc\n"), src, 0, true)
	require.NoError(t, err)
	want := []string{"a", "b", "c"}
	assert.EqualArrays(t, src.Items(), want)
}

func TestStreamItems_StripsAnsi(t *testing.T) {
	src := ff.NewFeed()
	input := "\x1b[31mred\x1b[0m\nplain\n\x1b[1;32mboldgreen\x1b[m\n"
	err := streamItems(context.Background(), strings.NewReader(input), src, 0, true)
	require.NoError(t, err)
	want := []string{"red", "plain", "boldgreen"}
	assert.EqualArrays(t, src.Items(), want)
}

func TestReadFirstLine_StripsAnsi(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("\x1b[31mred\x1b[0m\nplain\n"))
	got, err := readFirstLine(r, true)
	require.NoError(t, err)
	assert.Equal(t, got, "red")
}

func TestReadFirstLine_KeepsAnsiWhenStripDisabled(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("\x1b[31mred\x1b[0m\n"))
	got, err := readFirstLine(r, false)
	require.NoError(t, err)
	assert.ContainsString(t, got, "\x1b[", "expected raw escape preserved, got %q", got)
}

func TestParseFlags_Ansi(t *testing.T) {
	cfg, err := parseFlags([]string{"--ansi"}, &bytes.Buffer{})
	require.NoError(t, err)
	assert.That(t, cfg.opt.Ansi, "Ansi should be true")
}

func TestStreamItems_KeepsAnsiWhenStripDisabled(t *testing.T) {
	src := ff.NewFeed()
	input := "\x1b[31mred\x1b[0m\n"
	err := streamItems(context.Background(), strings.NewReader(input), src, 0, false)
	require.NoError(t, err)
	items := src.Items()
	assert.Equal(t, len(items), 1)
	assert.ContainsString(t, items[0], "\x1b[", "expected raw escape preserved")
}

func TestRun_EmptyStdin(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(nil, strings.NewReader(""), &stdout, &stderr)
	assert.Equal(t, code, exitNoMatch)
}

func TestRun_HelpFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"-h"}, strings.NewReader(""), &stdout, &stderr)
	assert.Equal(t, code, exitOK)
	assert.ContainsString(t, stdout.String(), "Usage")
	assert.Equal(t, stderr.String(), "")
}

// TestMain runs ff itself when a test starts this binary with asFF set.
func TestMain(m *testing.M) {
	if os.Getenv(asFF) != "" {
		main()
	}
	os.Exit(m.Run())
}

const asFF = "GITGUM_TEST_AS_FF"

// REGRESSION: the value of a flag was taken for -h or -v.
func TestMain_ValueLooksLikeAFlag(t *testing.T) {
	for _, v := range []string{"-h", "--help", "-v", "--version", "--completion"} {
		cmd := exec.Command(os.Args[0], "-1", "-q", v)
		cmd.Env = append(os.Environ(), asFF+"=1")
		cmd.Stdin = strings.NewReader("other\nx" + v + "\n")
		out, err := cmd.Output()
		require.NoError(t, err, "-q %s", v)
		assert.Equal(t, string(out), "x"+v+"\n")
	}
}

func TestRun_Version(t *testing.T) {
	for _, arg := range []string{"-v", "--version"} {
		var stdout, stderr bytes.Buffer
		assert.Equal(t, run([]string{"--fast", arg}, strings.NewReader("a\n"), &stdout, &stderr), exitOK)
		assert.ContainsString(t, stdout.String(), "@")
		assert.Equal(t, stderr.String(), "")
	}
}

func TestRun_BadFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"--no-such-flag"}, strings.NewReader(""), &stdout, &stderr)
	assert.Equal(t, code, exitUsage)
}

// -1 shows nothing until all the input is in, so there is nothing to animate.
// Regression: every item still waited out the streaming delay.
func TestRun_SelectOneDoesNotThrottle(t *testing.T) {
	const items = 200
	input := strings.Repeat("hay\n", items) + "needle\n"
	var stdout, stderr bytes.Buffer
	start := time.Now()
	code := run([]string{"-1", "-q", "needle"}, strings.NewReader(input), &stdout, &stderr)
	assert.Equal(t, code, exitOK)
	assert.Equal(t, stdout.String(), "needle\n")
	assert.That(t, time.Since(start) < items*streamDelay/2, "took %v", time.Since(start))
}

// Regression: --ansi was missing from the help.
func TestUsage_ListsEveryFlag(t *testing.T) {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	defineFlags(fs, &config{})
	fs.VisitAll(func(f *flag.Flag) {
		name := "--" + f.Name
		if len(f.Name) == 1 {
			name = "-" + f.Name + ", --"
		}
		assert.ContainsString(t, usageText, " "+name, "%s is not in the help", name)
	})
}

// failingWriter fails its first write only.
type failingWriter struct{ bytes.Buffer }

func (w *failingWriter) Write(p []byte) (int, error) {
	if w.Cap() == 0 {
		w.Grow(1)
		return 0, errors.New("disk full")
	}
	return w.Buffer.Write(p)
}

// REGRESSION: ff exited 0 although the selection was never written.
func TestRun_FailedWriteIsAnError(t *testing.T) {
	for _, args := range [][]string{{"-1", "-q", "needle"}, {"-1", "-q", "needle", "--print-query"}} {
		var stderr bytes.Buffer
		code := run(args, strings.NewReader("hay\nneedle\n"), &failingWriter{}, &stderr)
		assert.Equal(t, code, exitUsage)
		assert.Equal(t, stderr.String(), "fuzzyfinder: write stdout: disk full\n")
	}
}
