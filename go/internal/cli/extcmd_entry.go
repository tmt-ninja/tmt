package cli

import (
	"context"
	"io"
	"os"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// NOT PORTED (CLI-43): Root-prefix diagnostics and dynamic completion.
func (app application) runAdapterCommand(ctx context.Context, args []string, stdout, stderr io.Writer) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	if args[0] == "api" {
		return app.runAPI(args[1:], stdout, stderr), true
	}
	if slices.Equal(args, []string{"help", "api"}) {
		return app.runAPI([]string{"--help"}, stdout, stderr), true
	}
	name, help := externalHelpCandidate(args)
	tail := args[1:]
	if help {
		tail = append(slices.Clip(args[2:]), "--help")
	} else {
		name = args[0]
		if grammar.child(name) != nil {
			return 0, false
		}
	}
	path, err := extcmd.Resolve(name, os.Getenv("PATH"))
	if err == nil && path == "" {
		if !help {
			return 0, false
		}
		_, err := publicPath(args[1:])
		jsonTail := args[2:]
		if stop := slices.Index(jsonTail, "--"); stop >= 0 {
			jsonTail = jsonTail[:stop]
		}
		failure := bindingFailure("USAGE_ERROR", err.Error(), 1)
		return publish(stdout, stderr, failure, slices.Contains(jsonTail, "--json")), true
	}
	asJSON := !help && slices.Contains(tail, "--json")
	if err == nil {
		root, failure := adapterRoot()
		if failure != nil {
			return publish(stdout, stderr, failure, asJSON), true
		}
		var failed func()
		if !help {
			failed = app.prepareExtensionWorkspaceMarker(ctx, root, name, tail)
		}
		err = extcmd.Execute(path, tail, root)
		if failed != nil {
			failed()
		}
	}
	failure := &output.Failure{Code: "EXTENSION_EXEC_FAILED", Message: err.Error(), Status: 1}
	return publish(stdout, stderr, failure, asJSON), true
}

func externalHelpCandidate(args []string) (string, bool) {
	if len(args) < 2 || args[0] != "help" {
		return "", false
	}
	name := args[1]
	return name, grammar.child(name) == nil && extcmd.ValidName(name)
}

func (app application) prepareExtensionWorkspaceMarker(ctx context.Context, root home.Root, name string, args []string) func() {
	if app.caller.lookup == nil || app.tmux == nil {
		return nil
	}
	raw, _ := app.caller.lookup("TMUX")
	pane, _ := app.caller.lookup("TMUX_PANE")
	claim, ok := parseCallerClaim(raw, pane)
	if !ok {
		return nil
	}
	client, err := app.tmux()
	if err != nil {
		return nil
	}
	return workspace.PrepareDispatchMarker(ctx, root, claim.pane, os.Getpid(), name, args, client)
}
