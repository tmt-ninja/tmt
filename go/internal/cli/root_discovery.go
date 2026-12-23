package cli

import (
	"context"
	"errors"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// rootDiscoveryFailure renders a managed root discovery failure (native
// ConfigPaths::discover, its rename refusal an INTERNAL_ERROR with the raw
// text) as each native command family does at its own discover() call; the
// rest pass it through (Failure::from). Each entry calls the family's own
// helper.
func rootDiscoveryFailure(path []string, failure *output.Failure) *output.Failure {
	sub := ""
	if len(path) > 1 {
		sub = path[1]
	}
	switch path[0] {
	case "identity":
		// identity_command.rs:153; rename is a binding command.
		if sub != "mv" {
			return identityOperationFailure()
		}
	case "x":
		if sub == "flow" {
			// exchange_flow_command.rs:23-24.
			return exchangeFlowFailure(errors.New(failure.Message))
		}
		// exchange_command.rs:72 and exchange_command/listen.rs:150.
		return exchangeUnavailable()
	case "inbox", "answer":
		// answer_command.rs:141.
		return incomingFailure(errors.New(failure.Message))
	case "reply", "result":
		// response_command.rs:187.
		return responseServiceFailure(errors.New(failure.Message))
	case "notes":
		// notes_command.rs:34.
		return notesUnavailable()
	case "role", "preamble":
		// profile_command.rs:141-142: the kind's error code.
		code := map[string]string{"role": "ROLE_ERROR", "preamble": "PREAMBLE_ERROR"}[path[0]]
		return bindingFailure(code, "Could not discover profile storage.", 1)
	case "tick", "service":
		// tick_command.rs:75-76 (status) and :98-101 (every other operation).
		return &output.Failure{Code: "CONFIG_ERROR", Message: "Could not resolve clock paths.", Status: 1}
	case "orch":
		// orch_command.rs:129-130.
		return &output.Failure{Code: "CONFIG_ERROR", Message: "Could not resolve configuration paths.", Status: 1}
	case "room":
		// room_command.rs:84-85; a room dispatch passes it through
		// (room_command/dispatch.rs:55).
		if sub != "send" && sub != "broadcast" {
			return &output.Failure{Code: "CONFIG_ERROR", Message: "Could not resolve configuration paths.", Status: 1}
		}
	case "storage":
		// storage_command.rs:203-214.
		return storageReportFailure(errors.New(failure.Message))
	case "mcp":
		// mcp_command.rs:88-89.
		return mcpUnavailable()
	}
	return failure
}

// commandRoot is a command family's data root, or the refusal of its
// discovery. A family that takes one reads no path before discover, its own
// discovery point, so a refused root is never read.
type commandRoot struct {
	root    *home.Root
	refused *output.Failure
}

func resolvedRoot(root home.Root) commandRoot { return commandRoot{root: &root} }

// discover is the family's discovery point: the root, or the family's own
// rendering of the refused discovery.
func (c commandRoot) discover() (home.Root, *output.Failure) {
	if c.root == nil {
		return home.Root{}, c.refused
	}
	return *c.root, nil
}

// runRefusedRoot runs the families whose native command does its own checks
// before ConfigPaths::discover (identity_context::required, input and body
// reads), so a refused discovery is reported at their discovery point. Every
// other family refuses in execute.
func (app application) runRefusedRoot(ctx context.Context, inv invocation, refused *output.Failure, stderr io.Writer) (output.Report, bool) {
	source := commandRoot{refused: refused}
	switch inv.path[0] {
	case "x", "inbox", "answer", "reply", "result":
		return app.runRequest(ctx, source, inv, stderr), true
	case "notes":
		return app.runNotes(ctx, source, inv), true
	case "role", "preamble":
		return app.runProfile(ctx, source, inv), true
	}
	return nil, false
}
