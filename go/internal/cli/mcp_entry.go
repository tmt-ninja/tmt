package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/mcp"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func init() {
	command := grammar.child("mcp")
	if command == nil {
		grammar.children = append(grammar.children, commandSpec{name: "mcp"})
		command = &grammar.children[len(grammar.children)-1]
	}
	command.options = []string{"identity"}
	command.humanOnly = true
}

func (app application) runMCP(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	// The parser requires --identity; an empty value is a selector that the
	// identity lookup refuses, as native's (status 3, not found), before
	// the server checks its stdio.
	selector := inv.options["identity"]
	store, err := storage.Open(ctx, root)
	if err != nil {
		return publish(stdout, stderr, mcpUnavailable(), false)
	}
	identity, failure := readMCPIdentity(ctx, store, selector, false)
	closeErr := store.Close()
	if failure != nil {
		return publish(stdout, stderr, failure, false)
	}
	if closeErr != nil {
		return publish(stdout, stderr, mcpUnavailable(), false)
	}
	file, ok := stdout.(*os.File)
	if !ok || app.stdin == nil {
		return publish(stdout, stderr, mcpUnavailable(), false)
	}
	pinned := identity.ID
	app.requestDiagnostics = stderr
	err = mcp.Serve(app.stdin, file, Version, func(tool mcp.ToolCall) (any, bool) {
		report := app.callMCPTool(ctx, root, pinned, tool)
		return report.JSON(), report.ExitStatus() != 0
	})
	if err != nil {
		return publish(stdout, stderr, mcpUnavailable(), false)
	}
	return 0
}

func mcpUnavailable() *output.Failure {
	return bindingFailure("MCP_UNAVAILABLE", "The local MCP server could not continue.", 1)
}

func readMCPIdentity(ctx context.Context, store ports.Store, selector string, pinned bool) (*core.Identity, *output.Failure) {
	var identity *core.Identity
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if pinned {
			identity, err = tx.Identities().FindByID(core.IdentityID(selector))
		} else {
			identity, err = core.ResolveIdentity(tx.Identities(), selector)
		}
		return err
	})
	// Native resolves any selector and answers one that names no identity
	// as not found, including an empty, pane-like or over-long name.
	invalidName := errors.Is(err, core.ErrNameEmptyOrControl) || errors.Is(err, core.ErrNamePaneTarget) ||
		errors.Is(err, core.ErrNameTooLong)
	switch {
	case err != nil && !invalidName:
		return nil, mcpUnavailable()
	case identity == nil:
		return nil, identityMissing(selector)
	case identity.Lifetime != core.LifetimeSaved:
		return nil, bindingFailure("MCP_SAVED_IDENTITY_REQUIRED", "MCP requires an existing saved identity.", 1)
	default:
		return identity, nil
	}
}

func (app application) callMCPTool(ctx context.Context, root home.Root, pinned core.IdentityID, tool mcp.ToolCall) (report output.Report) {
	store, err := storage.Open(ctx, root)
	if err != nil {
		return mcpUnavailable()
	}
	defer func() {
		if err := store.Close(); err != nil && report.ExitStatus() == 0 {
			report = bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
		}
	}()
	identity, failure := readMCPIdentity(ctx, store, string(pinned), true)
	if failure != nil {
		return failure
	}
	app.store = store
	app.requests = storage.NewRequestService(store, wallClock{})
	return app.callMCPResource(ctx, root, identity, tool)
}

func (app application) callMCPResource(ctx context.Context, root home.Root, identity *core.Identity, tool mcp.ToolCall) output.Report {
	switch tool.Name {
	case "tmt_operation", "tmt_send":
		return app.callMCPDispatch(ctx, root, identity, tool)
	case "tmt_list":
		return app.runIdentity(ctx, root, invocation{path: []string{"identity", "ls"}, json: true})
	case "tmt_inbox":
		var from *core.Identity
		if tool.From != nil {
			err := app.store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				from, err = core.ResolveIdentity(tx.Identities(), *tool.From)
				return err
			})
			if err != nil {
				return bindingFailure("IDENTITY_ERROR", "Could not read identity storage.", 1)
			}
			if from == nil {
				return identityMissing(*tool.From)
			}
		}
		var limit uint64
		if tool.Limit != nil {
			limit = *tool.Limit
		}
		return app.inbox(ctx, identity, from, limit)
	case "tmt_request":
		inv := invocation{path: []string{"x", "show"}, operands: []string{string(tool.RequestID)},
			options: map[string]string{"incoming": ""}, json: true}
		return app.exchangeForIdentity(ctx, inv, identity)
	case "tmt_result":
		return app.result(ctx, string(tool.RequestID))
	case "tmt_answer":
		return app.answer(ctx, root, identity, nil, &tool.RequestID, tool.Message)
	case "tmt_ack":
		inv := invocation{path: []string{"x", "ack"}, operands: []string{string(tool.RequestID)},
			options: map[string]string{"revision": strconv.FormatUint(tool.Revision, 10)}, json: true}
		return app.mutateExchange(ctx, inv, identity, core.XIncoming)
	default:
		return mcpUnavailable()
	}
}
