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

// Run handles offline help and version before any Core or state discovery.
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
	if networkCommand(args) && !(len(args) == 2 && (args[1] == "--help" || args[1] == "-h")) {
		return result(runNetwork(args, stdout, stderr), true, stdout, stderr)
	}
	if len(args) == 3 {
		if word == "backup" && args[1] == "objects" && (args[2] == "--help" || args[2] == "-h") ||
			word == "help" && args[1] == "backup" && args[2] == "objects" {
			return showHelp(stdout, commandHelp["backup"])
		}
		action := ""
		if word == "members" && (args[2] == "-h" || args[2] == "--help") {
			action = args[1]
		}
		if word == "help" && args[1] == "members" {
			action = args[2]
		}
		if action != "" {
			if spec, found := memberHelp(action); found {
				return showHelp(stdout, spec)
			}
		}
	}
	if len(args) == 2 {
		if word == "help" {
			if spec, found := helpFor(args[1]); found {
				return showHelp(stdout, spec)
			}
			word = args[1]
		} else if spec, found := helpFor(word); found && (args[1] == "--help" || args[1] == "-h") {
			return showHelp(stdout, spec)
		}
	}
	if (word == "status" || word == "stop") && args[0] == word {
		return discovery(word, args[1:], stdout, stderr)
	}
	if word == "serve" && args[0] == word {
		opts, err := parseServe(args[1:])
		if err != nil {
			return optionFailure(stderr, err)
		}
		return result(serve(opts, stdout, stderr), opts.json, stdout, stderr)
	}
	if _, found := commandHelp[word]; args[0] == word && (found || word == "launch") {
		c, err := parseCommand(args)
		if err != nil {
			return optionFailure(stderr, err)
		}
		c.out, c.stderr = stdout, stderr
		err = c.execute()
		if err != nil && c.name == "launch" {
			e := failure(err)
			_ = writeJSON(stdout, map[string]any{"version": 1, "error": map[string]string{"code": e.Code, "message": e.Message}})
			return 1
		}
		return result(err, c.json, stdout, stderr)
	}
	_, _ = fmt.Fprintf(stderr, "error: unrecognized subcommand '%s'\n\nUsage: %s [OPTIONS] <COMMAND>\n\nFor more information, try '--help'.\n", clistyle.Escape(word), program)
	return 1
}

func optionFailure(stderr *os.File, err error) int {
	_, _ = fmt.Fprintf(stderr, "error: %s\n\nFor more information, try '--help'.\n", err)
	return 1
}

func showHelp(file *os.File, help clistyle.HelpSpec) int {
	err := clistyle.WriteHelp(file, clistyle.OutputTerminal(file, false, nil), help)
	if err != nil {
		return 1
	}
	return 0
}
