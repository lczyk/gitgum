package main

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	flags "github.com/jessevdk/go-flags"
	"github.com/lczyk/assert"
	"github.com/lczyk/gitgum/internal/ui"
)

// parseOnly parses args the way main does, without running the command.
func parseOnly(t *testing.T, args ...string) (*Options, error) {
	t.Helper()
	var opts Options
	parser := newParser(&opts)
	parser.CommandHandler = func(flags.Commander, []string) error { return nil }
	_, err := parser.ParseArgs(args)
	return &opts, err
}

// -n takes its number attached, after "=" or as the next argument, and a
// negative one is still a number rather than the next flag.
func TestTreeCountSpellings(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"tree"}, 0},
		{[]string{"tree", "-n", "100"}, 100},
		{[]string{"tree", "-n100"}, 100},
		{[]string{"tree", "-n=100"}, 100},
		{[]string{"tree", "--max-count", "100"}, 100},
		{[]string{"tree", "--max-count=100"}, 100},
		{[]string{"tree", "-n", "-1"}, -1},
		{[]string{"tree", "-n-1"}, -1},
		{[]string{"tree", "-n=-1"}, -1},
		{[]string{"tree", "--max-count=-1"}, -1},
		{[]string{"t", "-rn", "-1"}, -1},
	} {
		opts, err := parseOnly(t, tc.args...)
		assert.NoError(t, err, tc.args)
		assert.Equal(t, int(opts.Tree.Count), tc.want, tc.args)
	}
	// What -n cannot mean is a usage error, caught before the command runs.
	for _, args := range [][]string{
		{"tree", "-n"}, {"tree", "-n", "many"}, {"tree", "-n=1.5"},
		{"tree", "-n", "0"}, {"tree", "-n0"}, {"tree", "-n", "-2"}, {"tree", "-n=-100"},
	} {
		_, err := parseOnly(t, args...)
		var flagsErr *flags.Error
		assert.That(t, errors.As(err, &flagsErr), "%v: want a flag error, got %v", args, err)
		assert.Equal(t, report(err), exitUsage, args)
	}
}

// --watch takes an optional interval, which has to be attached: a separate
// word after it stays a positional argument.
func TestWatchSpellings(t *testing.T) {
	type picked struct {
		on       bool
		interval time.Duration
	}
	get := map[string]func(*Options) picked{
		"status": func(o *Options) picked {
			if o.Status.Watch == nil {
				return picked{}
			}
			return picked{true, time.Duration(*o.Status.Watch)}
		},
		"tree": func(o *Options) picked {
			if o.Tree.Watch == nil {
				return picked{}
			}
			return picked{true, time.Duration(*o.Tree.Watch)}
		},
		"diff": func(o *Options) picked {
			if o.Diff.Watch == nil {
				return picked{}
			}
			return picked{true, time.Duration(*o.Diff.Watch)}
		},
	}
	for cmd, watch := range get {
		for _, tc := range []struct {
			flag string
			want picked
		}{
			{"", picked{}},
			{"-w", picked{true, 2 * time.Second}},
			{"--watch", picked{true, 2 * time.Second}},
			{"-w5", picked{true, 5 * time.Second}},
			{"-w=5", picked{true, 5 * time.Second}},
			{"-w3s", picked{true, 3 * time.Second}},
			{"--watch=1500ms", picked{true, 1500 * time.Millisecond}},
			{"--watch=0.1", picked{true, time.Second}},
		} {
			args := []string{cmd}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			opts, err := parseOnly(t, args...)
			assert.NoError(t, err, args)
			assert.Equal(t, watch(opts), tc.want, args)
		}
		_, err := parseOnly(t, cmd, "--watch=soon")
		assert.That(t, err != nil, "%s --watch=soon should not parse", cmd)
	}

	// A section list after a bare -w is still the section list.
	opts, err := parseOnly(t, "status", "-w", "b,r")
	assert.NoError(t, err)
	assert.Equal(t, time.Duration(*opts.Status.Watch), 2*time.Second)
	assert.That(t, opts.Status.Args.Sections != nil && *opts.Status.Args.Sections == "b,r", "sections lost")
}

// A flag belongs after its command. Ahead of it, it is a top-level flag,
// and there is no top-level watch.
func TestCommandFlagsAreNotHoisted(t *testing.T) {
	for _, args := range [][]string{{"-w", "status"}, {"--watch", "tree"}, {"-n", "5", "tree"}} {
		_, err := parseOnly(t, args...)
		var flagsErr *flags.Error
		assert.That(t, errors.As(err, &flagsErr) && flagsErr.Type == flags.ErrUnknownFlag, "%v: want an unknown-flag error, got %v", args, err)
	}
}

// Every spelling of the worktree commands resolves, the ones added outside the
// struct tags included.
func TestWorktreeSwitchSpellings(t *testing.T) {
	parser := newParser(&Options{})
	for spelling, want := range map[string]string{
		"worktree-switch":  "worktree-switch",
		"w":                "worktree-switch",
		"worktree-switch+": "worktree-switch",
		"w+":               "worktree-switch",
		"worktree-switch-": "worktree-switch-",
		"w-":               "worktree-switch-",
	} {
		c := parser.Find(spelling)
		assert.That(t, c != nil && c.Name == want, "%q resolves to %v, want %q", spelling, c, want)
	}
}

// Ensures every field of Options implements flags.Commander. A wrong Execute
// signature would otherwise silently become a no-op at runtime (command parses,
// exits 0, prints nothing).
func TestAllCommandsImplementCommander(t *testing.T) {
	commanderType := reflect.TypeOf((*flags.Commander)(nil)).Elem()
	optsType := reflect.TypeOf(Options{})

	assert.That(t, optsType.NumField() > 0, "Options has no fields")

	for i := 0; i < optsType.NumField(); i++ {
		field := optsType.Field(i)

		// go-flags silently ignores fields without the command: tag, so they'd
		// never actually be registered — catch that here.
		assert.That(t, field.Tag.Get("command") != "",
			"%s: missing command: struct tag — go-flags will silently skip this field", field.Name)

		// go-flags accepts a missing description: tag but shows empty help text — catch that here.
		assert.That(t, field.Tag.Get("description") != "",
			"%s: missing description: struct tag — command will have empty help text in gg --help", field.Name)

		ptrType := reflect.PointerTo(field.Type)
		assert.That(t, ptrType.Implements(commanderType),
			"%s (%s) does not implement flags.Commander — check Execute signature is Execute(args []string) error", field.Name, field.Type)
	}
}

// report is the single place that decides how a run ends, so the mapping from
// kind of error to exit code is worth pinning directly -- the cancel path in
// particular needs a tty to reach end-to-end.
func TestReport(t *testing.T) {
	cases := map[string]struct {
		err  error
		want int
	}{
		"help is not a failure":        {&flags.Error{Type: flags.ErrHelp, Message: "usage"}, exitOK},
		"a bad flag is a usage error":  {&flags.Error{Type: flags.ErrUnknownFlag, Message: "nope"}, exitUsage},
		"a cancelled prompt is 130":    {ui.ErrCancelled, exitCancelled},
		"a wrapped cancel is still130": {fmt.Errorf("confirming push: %w", ui.ErrCancelled), exitCancelled},
		"anything else fails":          {errors.New("git exploded"), exitFailure},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := report(tc.err); got != tc.want {
				t.Errorf("report(%v) = %d, want %d", tc.err, got, tc.want)
			}
		})
	}
}
