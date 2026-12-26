package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// terminalReferencePrefix is how a message refers to one extra terminal;
// the id alone selects it (native terminal_command.rs REFERENCE_PREFIX).
const terminalReferencePrefix = "tmt/terminal/"

// runTerminal is native terminal_command.rs for ls and read: it resolves a
// member name from storage, never probes a host, and asks Core through the
// extension API's terminal.* operations, printing the answer.
func (app application) runTerminal(ctx context.Context, root home.Root, inv invocation) output.Report {
	server := api.Server{Root: root}
	switch inv.path[1] {
	case "ls":
		id, name, failure := app.terminalMember(ctx, root, inv.operands[0])
		if failure != nil {
			return failure
		}
		body, failure := terminalCall(ctx, server, "terminal.list", map[string]string{"identityId": string(id)})
		if failure != nil {
			return failure
		}
		var listing struct {
			Terminals []terminalRow `json:"terminals"`
		}
		if json.Unmarshal(body, &listing) != nil || listing.Terminals == nil || !validTerminalRows(listing.Terminals) {
			return coreAnswerUnreadable()
		}
		return terminalListReport{member: name, resource: body, terminals: listing.Terminals, now: time.Now()}
	case "send":
		return app.runTerminalSend(ctx, root, inv)
	default:
		reference := inv.operands[0]
		id := strings.TrimPrefix(reference, terminalReferencePrefix)
		if !pty.IsAuxiliaryID(id) {
			return bindingFailure("USAGE_ERROR", fmt.Sprintf("'%s' is not a terminal reference; use tmt/terminal/<id>.", reference), 1)
		}
		body, failure := terminalCall(ctx, server, "terminal.read", map[string]string{"terminalId": id})
		if failure != nil {
			return failure
		}
		var screen struct {
			Text *string `json:"text"`
		}
		if json.Unmarshal(body, &screen) != nil || screen.Text == nil {
			return coreAnswerUnreadable()
		}
		return terminalScreenReport{resource: body, text: *screen.Text}
	}
}

// terminalMember is the member's identity id and name; a name is read from
// storage and never probes a host.
func (app application) terminalMember(ctx context.Context, root home.Root, member string) (core.IdentityID, core.Name, *output.Failure) {
	store := app.store
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return "", "", storeOpenFailure(err, bindingFailure("STORAGE_UNAVAILABLE", "Could not access identity storage.", 1))
		}
		defer opened.Close()
		store = opened
	}
	var identity *core.Identity
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = resolveSelectedIdentity(tx, identitySelection{explicit: &member})
		return err
	})
	if err != nil {
		var typed *output.Failure
		if errors.As(err, &typed) {
			return "", "", typed
		}
		return "", "", bindingFailure("STORAGE_UNAVAILABLE", "Could not access identity storage.", 1)
	}
	return identity.ID, identity.Name, nil
}

// terminalCall is native terminal_command.rs call: Core's fault keeps its
// code and message, NAME_NOT_FOUND exits 3.
func terminalCall(ctx context.Context, server api.Server, operation string, input any) ([]byte, *output.Failure) {
	body, fault := server.Execute(ctx, operation, input)
	if fault != nil {
		status := 1
		if fault.Code == "NAME_NOT_FOUND" {
			status = 3
		}
		return nil, bindingFailure(fault.Code, fault.Message, status)
	}
	return body, nil
}

func coreAnswerUnreadable() *output.Failure {
	return bindingFailure("API_UNAVAILABLE", "Could not read Core's answer.", 1)
}

// terminalRow is one terminal.list row; names are untrusted display text
// Core already cleaned.
type terminalRow struct {
	TerminalID *string `json:"terminalId"`
	Busy       *bool   `json:"busy"`
	CreatedMs  *uint64 `json:"createdMs"`
	Name       *string `json:"name"`
	Shell      *string `json:"shell"`
	Program    *string `json:"program"`
}

func validTerminalRows(rows []terminalRow) bool {
	for _, row := range rows {
		if row.TerminalID == nil || row.Busy == nil || row.CreatedMs == nil {
			return false
		}
	}
	return true
}

// running is native running: the shell when idle, else its foreground program.
func (row terminalRow) running() string {
	switch {
	case *row.Busy && row.Program != nil:
		return "busy " + *row.Program
	case *row.Busy:
		return "busy"
	case row.Shell != nil:
		return "idle " + *row.Shell
	default:
		return "idle"
	}
}

type terminalListReport struct {
	member    core.Name
	resource  json.RawMessage
	terminals []terminalRow
	now       time.Time
}

func (r terminalListReport) ExitStatus() int            { return 0 }
func (r terminalListReport) HumanStream() output.Stream { return output.Stdout }
func (r terminalListReport) JSON() any                  { return r.resource }

func (r terminalListReport) Human(w io.Writer) error {
	if len(r.terminals) == 0 {
		_, err := fmt.Fprintf(w, "%s has no extra terminals.\n", r.member)
		return err
	}
	rows := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnFixed)
	for _, row := range r.terminals {
		name := "-"
		if row.Name != nil {
			name = *row.Name
		}
		created := time.UnixMilli(int64(*row.CreatedMs))
		rows.AddRow(
			clistyle.Cell{Text: name},
			clistyle.Cell{Text: row.running()},
			clistyle.Cell{Text: clistyle.RelativeTime(max(r.now.Sub(created), 0)), Token: clistyle.TokenDim},
			clistyle.Cell{Text: terminalReferencePrefix + *row.TerminalID},
		)
	}
	count := len(r.terminals)
	return clistyle.WriteList(w, outputTerminal(w), []clistyle.ListSection{{Title: "terminals", Count: &count, Rows: rows}})
}

type terminalScreenReport struct {
	resource json.RawMessage
	text     string
}

func (r terminalScreenReport) ExitStatus() int            { return 0 }
func (r terminalScreenReport) HumanStream() output.Stream { return output.Stdout }
func (r terminalScreenReport) JSON() any                  { return r.resource }

// Human prints the screen as is: Core already dropped control, bidi and
// hidden characters.
func (r terminalScreenReport) Human(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s\n", r.text)
	return err
}

// runTerminalSend is native terminal_command.rs send: the line rule first,
// then the sender from the caller's own bound pane only, then Core decides
// whether the line types now or waits for the person.
func (app application) runTerminalSend(ctx context.Context, root home.Root, inv invocation) output.Report {
	reference := inv.operands[0]
	id := strings.TrimPrefix(reference, terminalReferencePrefix)
	if !pty.IsAuxiliaryID(id) {
		return bindingFailure("USAGE_ERROR", fmt.Sprintf("'%s' is not a terminal reference; use tmt/terminal/<id>.", reference), 1)
	}
	line, ok := api.TerminalSendLine(inv.operands[1])
	if !ok {
		return bindingFailure("TERMINAL_SEND_INVALID",
			"Send one nonblank line of at most 4096 bytes, without newlines, tabs or control characters. Nothing was sent.", 1)
	}
	sender, failure := app.terminalSender(ctx, root)
	if failure != nil {
		return failure
	}
	server := api.Server{Root: root, DispatchDelivery: app.apiDispatchDelivery(root)}
	body, fault := server.TerminalSend(ctx, sender, id, line)
	if fault != nil {
		return bindingFailure(fault.Code, fault.Message, 1)
	}
	var sent struct {
		State      string `json:"state"`
		TerminalID string `json:"terminalId"`
		SendID     string `json:"sendId"`
	}
	if json.Unmarshal(body, &sent) != nil {
		return coreAnswerUnreadable()
	}
	return terminalSentReport{resource: body, state: sent.State, terminalID: sent.TerminalID, sendID: sent.SendID}
}

// terminalSender is native terminal_command.rs caller: the identity bound to
// the pane this runs from; anything else has no sender, and nothing is sent.
func (app application) terminalSender(ctx context.Context, root home.Root) (core.IdentityID, *output.Failure) {
	ambiguous := bindingFailure("CALLER_IDENTITY_AMBIGUOUS",
		"Send from your own agent pane: this pane is not bound to one agent, so the sender is unknown. Nothing was sent.", 1)
	claim, probe, failure := app.caller.observe(ctx)
	if failure != nil {
		if failure.Code == "IDENTITY_REQUIRED" {
			return "", ambiguous
		}
		return "", failure
	}
	store := app.store
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if err != nil {
			return "", storeOpenFailure(err, bindingFailure("STORAGE_UNAVAILABLE", "Could not access identity storage.", 1))
		}
		defer opened.Close()
		store = opened
	}
	var identity *core.Identity
	err := reconciled(store, identitySelection{claim: claim, probe: probe}).Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = resolveSelectedIdentity(tx, identitySelection{claim: claim, probe: probe})
		return err
	})
	if err != nil {
		var typed *output.Failure
		if errors.As(err, &typed) {
			if typed.Code == "IDENTITY_REQUIRED" {
				return "", ambiguous
			}
			return "", typed
		}
		return "", bindingFailure("STORAGE_UNAVAILABLE", "Could not access identity storage.", 1)
	}
	return identity.ID, nil
}

type terminalSentReport struct {
	resource                  json.RawMessage
	state, terminalID, sendID string
}

func (r terminalSentReport) ExitStatus() int            { return 0 }
func (r terminalSentReport) HumanStream() output.Stream { return output.Stdout }
func (r terminalSentReport) JSON() any                  { return r.resource }

func (r terminalSentReport) Human(w io.Writer) error {
	if r.state == "typed" {
		_, err := fmt.Fprintf(w, "Typed into %s%s.\n", terminalReferencePrefix, r.terminalID)
		return err
	}
	_, err := fmt.Fprintf(w, "Waiting for the person to Allow or Deny (up to 10 minutes); the answer arrives as the result of request %s.\n", r.sendID)
	return err
}
