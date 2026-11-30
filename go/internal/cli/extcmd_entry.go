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

// NOT PORTED (CLI-43): External help-tail rewriting and root-prefix diagnostics.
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
	if grammar.child(args[0]) != nil {
		return 0, false
	}
	path, err := extcmd.Resolve(args[0], os.Getenv("PATH"))
	if err == nil && path == "" {
		return 0, false
	}
	if err == nil {
		root, failure := adapterRoot()
		if failure != nil {
			return publish(stdout, stderr, failure, slices.Contains(args[1:], "--json")), true
		}
		failed := app.prepareExtensionWorkspaceMarker(ctx, root, args[0], args[1:])
		err = extcmd.Execute(path, args[1:], root)
		if failed != nil {
			failed()
		}
	}
	failure := &output.Failure{Code: "EXTENSION_EXEC_FAILED", Message: err.Error(), Status: 1}
	return publish(stdout, stderr, failure, slices.Contains(args[1:], "--json")), true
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
