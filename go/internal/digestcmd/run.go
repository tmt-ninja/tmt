// Package digestcmd implements the separately installed tmt-digest executable.
package digestcmd

import (
	_ "embed"
	"fmt"
	"io"
	"os"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// Version is substituted by the extension archive build.
var Version = "0.1.0-dev"

// The extension skill in extensions/tmt-digest is the source for this embedded
// copy. The executable test verifies that the exact bytes agree.
//
//go:generate cp ../../../extensions/tmt-digest/skills/tmt-digest/SKILL.md skill.md
//go:embed skill.md
var skill string

// Run owns argument admission before any Core lookup or state access.
func Run(args []string, stdout, stderr *os.File) int {
	selected, err := parse(args)
	if err != nil {
		if slices.Contains(args, "--json") {
			selected.values["json"] = ""
			if selected.route == rulesRoute {
				return writeFailure(selected, stdout, stderr, operationError{"DIGEST_RULE_INVALID", err.Error()})
			}
			writeFailure(selected, stdout, stderr, operationError{"DIGEST_INPUT_INVALID", err.Error()})
			return 2
		}
		spec := commandHelp()[selected.route]
		if _, err := fmt.Fprintf(stderr, "error: %s\n\nUsage: %s", err, spec.Program); err != nil {
			return 1
		}
		if spec.Usage != "" {
			if _, err := fmt.Fprint(stderr, " "+spec.Usage); err != nil {
				return 1
			}
		}
		return writeExit(stderr, "\n\nFor more information, try '--help'.\n", 2)
	}
	switch {
	case selected.help:
		spec := commandHelp()[selected.route]
		if err := clistyle.WriteHelp(stdout, clistyle.OutputTerminal(stdout, false, nil), spec); err != nil {
			return 1
		}
		return 0
	case selected.version:
		return writeExit(stdout, "digest "+Version+"\n", 0)
	case selected.route == skillRoute:
		return writeExit(stdout, skill, 0)
	}
	return runOnline(selected, stdout, stderr)
}

func writeExit(out io.Writer, text string, code int) int {
	if _, err := io.WriteString(out, text); err != nil {
		return 1
	}
	return code
}

type operationError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeFailure(selected options, stdout, stderr *os.File, failure operationError) int {
	if selected.has("json") {
		document := struct {
			Version int            `json:"version"`
			Error   operationError `json:"error"`
		}{1, failure}
		if data, err := output.Marshal(document); err == nil {
			_, _ = stdout.Write(append(data, '\n'))
		}
	} else {
		_ = clistyle.WriteError(stderr, clistyle.DiagnosticTerminal(stderr, nil), failure.Message, "")
	}
	return 1
}
