// Package remotecmd owns the separately installed tmt-remote command.
package remotecmd

import (
	"fmt"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Version is set by the extension archive build.
var Version = "0.1.0-dev"

const program = "tmt remote"

// Run renders the offline CLI surfaces without discovering Core or opening Remote state.
func Run(args []string, stdout, stderr *os.File) int {
	if len(args) == 1 && (args[0] == "-V" || args[0] == "--version") {
		if _, err := fmt.Fprintln(stdout, "remote "+Version); err != nil {
			return 1
		}
		return 0
	}
	if len(args) == 0 {
		_ = showHelp(stderr, rootHelp())
		return 1
	}
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h" || args[0] == "help") {
		return showHelp(stdout, rootHelp())
	}
	word := args[0]
	if len(args) == 2 {
		if word == "help" {
			if spec, found := commandHelp[args[1]]; found {
				return showHelp(stdout, spec)
			}
			word = args[1]
		} else if spec, found := commandHelp[word]; found && (args[1] == "--help" || args[1] == "-h") {
			return showHelp(stdout, spec)
		}
	}
	if _, found := commandHelp[word]; found {
		_ = clistyle.WriteError(stderr, clistyle.OutputTerminal(stderr, false, nil), "Remote command is unavailable in this development build.", "")
		return 1
	}
	_, _ = fmt.Fprintf(stderr, "error: unrecognized subcommand '%s'\n\nUsage: %s [OPTIONS] <COMMAND>\n\nFor more information, try '--help'.\n", clistyle.Escape(word), program)
	return 1
}

func showHelp(file *os.File, help clistyle.HelpSpec) int {
	err := clistyle.WriteHelp(file, clistyle.OutputTerminal(file, false, nil), help)
	if err != nil {
		return 1
	}
	return 0
}
