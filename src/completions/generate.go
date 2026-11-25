// Package completions writes shell completion scripts. The gitgum ones are
// generated from a Spec of its command line; the fuzzyfinder ones are
// templates.
package completions

import (
	_ "embed"
	"fmt"
	"strings"
)

//go:embed fuzzyfinder.bash
var fuzzyfinderBash string

//go:embed fuzzyfinder.fish
var fuzzyfinderFish string

//go:embed fuzzyfinder.zsh
var fuzzyfinderZsh string

//go:embed fuzzyfinder.nu
var fuzzyfinderNu string

const Placeholder = "__GITGUM_CMD__"

var fuzzyfinderTemplates = map[string]string{
	"bash": fuzzyfinderBash,
	"fish": fuzzyfinderFish,
	"zsh":  fuzzyfinderZsh,
	"nu":   fuzzyfinderNu,
}

var generators = map[string]func(cmdName string, spec Spec) string{
	"bash": bashScript,
	"fish": fishScript,
	"zsh":  zshScript,
	"nu":   nuScript,
}

func errInvalidShell(shell string) error {
	return fmt.Errorf("invalid shell type '%s', must be one of: bash, fish, zsh, nu", shell)
}

// Render returns the gitgum completion script for the given shell, completing
// the command line spec describes under the name cmdName.
func Render(shell, cmdName string, spec Spec) (string, error) {
	generate, ok := generators[shell]
	if !ok {
		return "", errInvalidShell(shell)
	}
	return generate(cmdName, spec), nil
}

// RenderFuzzyfinder returns the fuzzyfinder completion script for the given
// shell. (`ff` is just the install-time short name; the canonical binary is
// fuzzyfinder.)
func RenderFuzzyfinder(shell, cmdName string) (string, error) {
	content, ok := fuzzyfinderTemplates[shell]
	if !ok {
		return "", errInvalidShell(shell)
	}
	return strings.ReplaceAll(content, Placeholder, cmdName), nil
}
