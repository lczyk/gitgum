package main

import (
	"errors"
	"fmt"
	"os"

	flags "github.com/jessevdk/go-flags"
	"github.com/lczyk/gitgum/internal/ui"
	"github.com/lczyk/gitgum/src/commands"
	vinfo "github.com/lczyk/gitgum/src/version"
	ver "github.com/lczyk/version/go"
)

// Exit codes, mirroring cmd/fuzzyfinder. 130 is what a shell reports for a
// Ctrl-C, so a cancelled prompt reads the same way as an interrupted process --
// and stays distinguishable from both success and a real failure, which is what
// lets a script tell "the user backed out" from "the tool broke".
const (
	exitOK        = 0
	exitFailure   = 1
	exitUsage     = 2
	exitCancelled = 130
)

func main() {
	os.Exit(run(os.Args[1:]))
}

// run is main with the arguments passed in and the exit code handed back.
func run(args []string) int {
	switch {
	case isVersionFlag(args):
		fmt.Println(ver.FormatVersion(vinfo.Version, vinfo.CommitSHA, vinfo.BuildDate, vinfo.BuildInfo))
		return exitOK
	case len(args) == 0, len(args) == 1 && args[0] == "help":
		// go-flags has no help command, and a bare call has nothing to run.
		args = []string{"--help"}
	}

	var opts commands.Options
	if _, err := commands.NewParser(&opts).ParseArgs(args); err != nil {
		return report(err)
	}
	return exitOK
}

// isVersionFlag reports whether args ask for the version. Only the first
// argument counts: past the command, -v belongs to the command.
func isVersionFlag(args []string) bool {
	return len(args) > 0 && (args[0] == "--version" || args[0] == "-v")
}

// report prints an error the way its kind deserves and returns the exit code
// to leave with. Help is not a failure and goes to stdout; a cancelled prompt
// is not a failure either and says nothing, since the picker vanishing is the
// feedback.
func report(err error) int {
	var flagsErr *flags.Error
	if errors.As(err, &flagsErr) {
		if flagsErr.Type == flags.ErrHelp {
			fmt.Fprintln(os.Stdout, err)
			return exitOK
		}
		fmt.Fprintln(os.Stderr, err)
		return exitUsage
	}
	if errors.Is(err, ui.ErrCancelled) {
		return exitCancelled
	}
	fmt.Fprintln(os.Stderr, err)
	return exitFailure
}
