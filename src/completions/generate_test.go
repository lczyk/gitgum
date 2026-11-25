package completions

import (
	"reflect"
	"strings"
	"testing"

	flags "github.com/jessevdk/go-flags"
	"github.com/lczyk/assert"
	"github.com/lczyk/assert/require"
)

func TestRender_Shells(t *testing.T) {
	spec := Spec{Commands: []Command{{Name: "tree", Aliases: []string{"t"}, Description: "Draw it"}}}
	for _, shell := range []string{"bash", "fish", "zsh", "nu"} {
		t.Run(shell, func(t *testing.T) {
			out, err := Render(shell, "gg", spec)
			require.NoError(t, err)
			assert.ContainsString(t, out, "gg")
			assert.ContainsString(t, out, "tree")

			out, err = RenderFuzzyfinder(shell, "ff")
			require.NoError(t, err)
			assert.ContainsString(t, out, "ff")
			assert.That(t, !strings.Contains(out, Placeholder), "placeholder should be replaced")
		})
	}

	_, err := Render("invalid", "gg", spec)
	assert.Error(t, err, "invalid shell type 'invalid'")
	_, err = RenderFuzzyfinder("invalid", "ff")
	assert.Error(t, err, "invalid shell type 'invalid'")
}

type specTestCommand struct {
	Force    bool    `short:"f" long:"force" description:"a switch"`
	Count    int     `short:"n" long:"count" description:"a number"`
	Name     string  `long:"name" description:"a string"`
	Watch    *string `short:"w" long:"watch" optional:"yes" optional-value:"2" description:"an optional value"`
	Secret   bool    `long:"secret" hidden:"yes" description:"not for completion"`
	Untagged string
	Args     struct {
		Level string `positional-arg-name:"LEVEL" description:"one of a few" required:"yes"`
		Extra string `positional-arg-name:"EXTRA" description:"anything"`
	} `positional-args:"yes"`
}

func (*specTestCommand) Execute([]string) error { return nil }

type specTestBare struct{}

func (*specTestBare) Execute([]string) error { return nil }

type specTestOptions struct {
	Run    specTestCommand `command:"run" alias:"r" description:"Run it"`
	Bare   specTestBare    `command:"bare" description:"Nothing to it"`
	Hidden specTestBare    `command:"internal" hidden:"yes" description:"Not listed"`
}

func TestFromParser(t *testing.T) {
	levels := []Choice{{Name: "low", Description: "Barely"}, {Name: "high", Description: "Fully"}}
	parser := flags.NewParser(&specTestOptions{}, flags.HelpFlag)
	// A tag can name one alias. Further ones are added on the parsed command.
	run := parser.Find("run")
	run.Aliases = append(run.Aliases, "go")
	got := FromParser(parser, map[string]map[string][]Choice{"run": {"LEVEL": levels}})

	want := Spec{Commands: []Command{
		{
			Name: "run", Aliases: []string{"r", "go"}, Description: "Run it",
			Flags: []Flag{
				{Short: "f", Long: "force", Description: "a switch"},
				{Short: "n", Long: "count", Description: "a number", Value: RequiredValue, Integer: true},
				{Long: "name", Description: "a string", Value: RequiredValue},
				{Short: "w", Long: "watch", Description: "an optional value", Value: OptionalValue},
			},
			Args: []Arg{
				{Name: "LEVEL", Description: "one of a few", Choices: levels},
				{Name: "EXTRA", Description: "anything", Optional: true},
			},
		},
		{Name: "bare", Description: "Nothing to it"},
	}}
	assert.That(t, reflect.DeepEqual(got, want), "spec mismatch:\n got %+v\nwant %+v", got, want)
}

// Choices for an argument that does not exist would otherwise vanish without
// a trace the day the argument is renamed.
func TestFromParser_UnmatchedChoicesPanic(t *testing.T) {
	for name, choices := range map[string]map[string]map[string][]Choice{
		"no such argument": {"run": {"LEVELS": {{Name: "x"}}}},
		"no such command":  {"walk": {"LEVEL": {{Name: "x"}}}},
		"hidden command":   {"internal": {"LEVEL": {{Name: "x"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			parser := flags.NewParser(&specTestOptions{}, flags.HelpFlag)
			assert.Panic(t, func() { FromParser(parser, choices) }, func(t testing.TB, rec any) {
				assert.ContainsString(t, rec.(string), "not an argument of any command")
			})
		})
	}
}

func TestNuIdent(t *testing.T) {
	for in, want := range map[string]string{
		"LEVEL":           "level",
		"[REMOTE/]NUMBER": "remote_number",
		"two words":       "two_words",
		"--":              "arg",
		"":                "arg",
	} {
		assert.Equal(t, nuIdent(in), want, in)
	}
}
