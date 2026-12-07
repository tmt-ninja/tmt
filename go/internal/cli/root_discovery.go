package cli

import (
	"errors"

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
	case "tick":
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

// identityBeforeDiscovery names the families whose native command requires an
// identity (identity_context::required: --identity or a verified caller pane)
// before it discovers the root: exchange_command.rs run and listen.rs:149,
// answer_command.rs:120 (inbox, answer), notes_command.rs:36 and
// profile_command.rs:137 (role show and clear; role set reads its input
// first, so it keeps the discovery failure).
func identityBeforeDiscovery(path []string) bool {
	sub := ""
	if len(path) > 1 {
		sub = path[1]
	}
	switch path[0] {
	case "x":
		return sub != "flow"
	case "inbox", "answer", "notes":
		return true
	case "role":
		return sub != "set"
	}
	return false
}
