package commands

import (
	flags "github.com/jessevdk/go-flags"
	"github.com/lczyk/gitgum/src/completions"
)

// Options is the command table: one field per command, which go-flags reads
// off the tags. The shell completions are generated from the same table, so a
// command or flag added here needs no second mention anywhere.
type Options struct {
	Clone      CloneCommand      `command:"clone" description:"Clone a repository, applying gg doctor's naming rules"`
	Switch     SwitchCommand     `command:"switch" alias:"sw" description:"Switch to a branch interactively"`
	Branch     BranchCommand     `command:"branch" alias:"b" description:"Create a new branch off an existing one and switch to it"`
	CheckoutPR CheckoutPRCommand `command:"checkout-pr" description:"Checkout a pull request from a remote repository"`
	AddRemote  AddRemoteCommand  `command:"add-remote" description:"Add a remote, applying gg doctor's naming rules"`
	Completion CompletionCommand `command:"completion" description:"Output shell completion script"`
	Status     StatusCommand     `command:"status" alias:"s" description:"Show the status of the current git repository"`
	Push       PushCommand       `command:"push" alias:"p" description:"Push the current branch to a remote repository"`
	Pull       PullCommand       `command:"pull" description:"Fetch and integrate the current branch's upstream"`
	Clean      CleanCommand      `command:"clean" description:"Discard working tree changes and untracked files"`
	Delete     DeleteCommand     `command:"delete" description:"Delete a local branch and optionally its remote tracking branch"`
	Empty      EmptyCommand      `command:"empty" description:"Create an empty commit and optionally push it"`
	Release    ReleaseCommand    `command:"release" description:"Bump VERSION (or latest tag), commit, and tag"`
	Tree       TreeCommand       `command:"tree" alias:"t" description:"Print a colored commit graph across all branches"`
	Diff       DiffCommand       `command:"diff" alias:"d" description:"Show the working-tree diff as a diffstat"`
	Doctor     DoctorCommand     `command:"doctor" description:"Diagnose known inconsistencies in the repo's remote/worktree layout"`
}

// NewParser builds the command line parser over opts.
func NewParser(opts *Options) *flags.Parser {
	// Deliberately not flags.Default: that bundles PrintErrors, which would
	// make go-flags a second printer alongside the commands themselves. One
	// owner for error text and exit codes means neither can disagree with the
	// other, and a message cannot be printed twice.
	parser := flags.NewParser(opts, flags.HelpFlag|flags.PassDoubleDash)
	parser.Name = "gitgum"
	parser.Usage = "[OPTIONS] COMMAND"
	opts.Completion.spec = completions.FromParser(parser, completionChoices())
	return parser
}

// CompletionSpec is the command line as the completion scripts describe it.
func CompletionSpec() completions.Spec {
	var opts Options
	NewParser(&opts)
	return opts.Completion.spec
}

// completionChoices lists, per command and positional argument, the values
// that argument takes. The parser knows an argument's name but not what may
// go in it.
func completionChoices() map[string]map[string][]completions.Choice {
	sections := make([]completions.Choice, len(sectionOrder))
	for i, sec := range sectionOrder {
		sections[i] = completions.Choice{Name: sec.id, Description: sec.about}
	}
	levels := make([]completions.Choice, len(diffModes))
	for i, m := range diffModes {
		levels[i] = completions.Choice{Name: m, Description: diffModeAbout[m]}
	}
	return map[string]map[string][]completions.Choice{
		"status": {"SECTIONS": sections},
		"diff":   {"LEVEL": levels},
		"release": {"BUMP": {
			{Name: "patch", Description: "Patch version bump"},
			{Name: "minor", Description: "Minor version bump"},
			{Name: "major", Description: "Major version bump"},
		}},
		"completion": {"SHELL": {
			{Name: "bash", Description: "Bourne Again SHell"},
			{Name: "fish", Description: "Friendly Interactive SHell"},
			{Name: "zsh", Description: "Z shell"},
			{Name: "nu", Description: "Nushell"},
		}},
	}
}
