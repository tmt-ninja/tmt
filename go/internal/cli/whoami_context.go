package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/exthooks"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const callerContextLimit = 4096

const unboundContextHint = "TMT: this pane has no identity. If the user wants TMT messaging here, they can run: " + flavor.Binary + " name <name> (-s to save)."

type callerContextCounts struct {
	Count   uint64 `json:"count"`
	Inspect string `json:"inspect"`
}

// Keep the wire order from native context_command/presentation.rs::document.
type callerContextDocument struct {
	Bound      bool                           `json:"bound"`
	ID         core.IdentityID                `json:"id"`
	Name       core.Name                      `json:"name"`
	Lifetime   core.Lifetime                  `json:"lifetime"`
	Role       *string                        `json:"role"`
	NotesPath  *string                        `json:"notesPath"`
	Originated callerContextCounts            `json:"originated"`
	Incoming   callerContextCounts            `json:"incoming"`
	Extensions []exthooks.ContextContribution `json:"extensions"`
	Truncated  bool                           `json:"truncated"`
	// CompactionReminder is set only for SessionStart context after compaction.
	CompactionReminder string `json:"compactionReminder,omitempty"`
	// OpenRequests is set only for SessionStart context: a heading, the oldest
	// unanswered requests and the command that reads them all.
	OpenRequests []string `json:"-"`
}

func (app application) whoamiContext(ctx context.Context, root home.Root, inv invocation) output.Report {
	// Native context_command.rs:45: a shared runtime host is unavailable.
	if requireIndependentHost(ctx, "") != nil {
		return unavailableCallerContext()
	}
	if app.caller.lookup == nil || app.tmux == nil {
		return unavailableCallerContext()
	}
	selection, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	claim, failure := resolveCallerClaim(selection, app.caller.lookup, app.caller.discover)
	if failure != nil {
		return unavailableCallerContext()
	}
	client, err := app.tmux()
	if err != nil {
		return unavailableCallerContext()
	}
	page, err := client.Discover(selection, claim.pane.Server, claim.pane.PaneID)
	if err != nil || page.Truncated || len(page.Candidates) != 1 {
		return unavailableCallerContext()
	}
	pane := page.Candidates[0]
	// Discovery has already rejected contradictory linked rows. Like the
	// native endpoint snapshot, context uses the pane's shared evidence.
	if pane.Pane != claim.pane || pane.Reason != "" || pane.Server.PID != claim.serverPID ||
		pane.Server.ID == "" || pane.Server.StartTime == "" || pane.Process.PID == 0 || pane.Process.StartIdentity == "" {
		return unavailableCallerContext()
	}
	observation := core.PaneObservation{
		ID: pane.Pane.PaneID, PID: pane.Process.PID, Incarnation: &pane.Process.StartIdentity, Marker: pane.Marker,
	}
	if !claim.matchesEndpoint(pane.Server, &observation) || app.contextTmuxSuppressed(selection, root, pane.Process) {
		return unavailableCallerContext()
	}
	external, err := host.ReadExternalApprovals(root).ContextExternalCallerWins(selection, process.Runner{},
		os.Getpid(), pane.Process, app.caller.lookup)
	if err != nil || external {
		return unavailableCallerContext()
	}
	// Native treats missing storage as unavailable even when an empty pane is
	// observable. The read-only adapter uses nil for an absent DB or endpoint.
	info, err := os.Lstat(root.Database)
	if err != nil || !info.Mode().IsRegular() {
		return unavailableCallerContext()
	}
	key := core.EndpointKey{Host: pane.Server.Host, ServerID: pane.Server.ID, PaneID: pane.Pane.PaneID}
	snapshot, err := storage.ReadCallerContext(ctx, root, key, uint64(wallClock{}.NowMs()))
	if err != nil {
		return unavailableCallerContext()
	}
	if snapshot == nil {
		if pane.Marker == nil {
			return unboundCallerContext()
		}
		return unavailableCallerContext()
	}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: pane.Server, Panes: []core.PaneObservation{observation}}
	if state, _ := core.EvaluateBinding(snapshot.Identity, &snapshot.Binding, probe); state != core.BindingActive {
		return unavailableCallerContext()
	}
	document, _ := verifiedCallerContext(ctx, root, *snapshot)
	report, err := boundedCallerContext(document, inv.json)
	if err != nil {
		return unavailableCallerContext()
	}
	return report
}

// contextTmuxSuppressed follows ordinary nested host selection for context:
// a nearer proved PTY owns the caller, while doubt leaves the tmux path.
func (app application) contextTmuxSuppressed(ctx context.Context, root home.Root, tmuxPane core.ProcessIncarnation) bool {
	id, _ := app.caller.lookup("TMT_PTY_PANE")
	socket, _ := app.caller.lookup("TMT_PTY_SOCKET")
	tmuxLocator, _ := app.caller.lookup("TMUX")
	tmuxPaneLocator, _ := app.caller.lookup("TMUX_PANE")
	if id == "" || socket == "" || tmuxLocator == "" && tmuxPaneLocator == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	observer := runtime.Observer{Process: process.Runner{}}
	pid := os.Getpid()
	chain, err := observer.PinnedCallerAncestry(ctx, pid)
	if err != nil {
		return errors.Is(err, process.ErrChildCleanupUnconfirmed)
	}
	member, err := pty.ObserveMemberCaller(ctx, root, id, socket, pid)
	if err != nil {
		return errors.Is(err, process.ErrChildCleanupUnconfirmed)
	}
	if member == nil {
		return false
	}
	prefix := contextPTYCallerPrefix(chain, *member, tmuxPane)
	if len(prefix) == 0 {
		return false
	}
	pids := make([]int, len(prefix))
	for i, link := range prefix {
		pids[i] = link.PID
	}
	fresh, err := observer.ObserveStarts(ctx, pids)
	if err != nil {
		return errors.Is(err, process.ErrChildCleanupUnconfirmed)
	}
	return ctx.Err() == nil && !slices.ContainsFunc(prefix, func(link runtime.Incarnation) bool {
		return !fresh[link.PID].Same(link)
	})
}

func contextPTYCallerPrefix(chain []runtime.Incarnation, member pty.MemberCallerEvidence, tmuxPane core.ProcessIncarnation) []runtime.Incarnation {
	depth := member.Depth
	if member.Relaunching || depth < 0 || depth >= len(chain)-1 {
		return nil
	}
	matches := func(link runtime.Incarnation, expected core.ProcessIncarnation) bool {
		return uint64(link.PID) == expected.PID && link.Start == expected.StartIdentity
	}
	if !matches(chain[depth], member.Program) || !matches(chain[depth+1], member.Supervisor) {
		return nil
	}
	prefix := chain[:depth+1]
	if slices.ContainsFunc(prefix, func(link runtime.Incarnation) bool { return matches(link, tmuxPane) }) {
		return nil
	}
	return prefix
}

// verifiedCallerContext is native context_command::verified_document for an
// already verified binding. It also returns the existing notes size.
func verifiedCallerContext(ctx context.Context, root home.Root, snapshot core.CallerContextSnapshot) (callerContextDocument, *uint64) {
	identity := snapshot.Identity
	notesPath, notesBytes := callerNotes(root, identity)
	return callerContextDocument{
		Bound: true, ID: identity.ID, Name: identity.Name, Lifetime: identity.Lifetime,
		Role: snapshot.Role, Truncated: snapshot.RoleTruncated, NotesPath: notesPath,
		Originated: callerContextWork(identity.ID, "x", snapshot.Originated),
		Incoming:   callerContextWork(identity.ID, "inbox", snapshot.Incoming),
		Extensions: exthooks.ContextContributions(ctx, root, process.Runner{}, identity.ID),
	}, notesBytes
}

func savedNotesIdentity(identity core.Identity) bool {
	return identity.Lifetime == core.LifetimeSaved && core.IsCanonicalIdentityID(string(identity.ID))
}

func callerNotesPath(root home.Root, identity core.Identity) *string {
	path, _ := callerNotes(root, identity)
	return path
}

// callerNotes is native notes::existing_metadata: the path and byte size of an
// existing regular notes file under the checked notes directories.
func callerNotes(root home.Root, identity core.Identity) (*string, *uint64) {
	if !savedNotesIdentity(identity) {
		return nil, nil
	}
	path := filepath.Join(root.Dir, "notes", string(identity.ID), "notes.md")
	if !utf8.ValidString(path) {
		return nil, nil
	}
	info, err := os.Lstat(root.Dir)
	if err != nil || !info.IsDir() {
		return nil, nil
	}
	base, err := os.OpenRoot(root.Dir)
	if err != nil {
		return nil, nil
	}
	defer base.Close()
	if err := sameDirectory(base, info); err != nil {
		return nil, nil
	}
	notes, err := checkedNotesDir(base, "notes")
	if err != nil {
		return nil, nil
	}
	defer notes.Close()
	member, err := checkedNotesDir(notes, string(identity.ID))
	if err != nil {
		return nil, nil
	}
	defer member.Close()
	entry, err := member.Lstat("notes.md")
	if err != nil || !entry.Mode().IsRegular() {
		return nil, nil
	}
	size := uint64(entry.Size())
	return &path, &size
}

func callerContextWork(id core.IdentityID, command string, count uint64) callerContextCounts {
	quoted := "'" + strings.ReplaceAll(string(id), "'", "'\\''") + "'"
	return callerContextCounts{Count: count, Inspect: flavor.Binary + " " + command + " --identity " + quoted + " --json"}
}

func unavailableCallerContext() bindingReport {
	return bindingReport{
		document: map[string]any{"bound": false, "status": "unavailable"},
		render:   func(io.Writer) error { return nil },
	}
}

func unboundCallerContext() bindingReport {
	return bindingReport{
		document: struct {
			Bound  bool   `json:"bound"`
			Status string `json:"status"`
			Hint   string `json:"hint"`
		}{Status: "unbound", Hint: unboundContextHint},
		render: func(w io.Writer) error { _, err := fmt.Fprintln(w, unboundContextHint); return err },
	}
}

func boundedCallerContext(doc callerContextDocument, jsonMode bool) (bindingReport, error) {
	for {
		var text string
		if jsonMode {
			text = callerContextJSON(doc)
		} else {
			text = doc.human()
		}
		if len(text) <= callerContextLimit {
			return bindingReport{
				document: doc,
				render:   func(w io.Writer) error { _, err := io.WriteString(w, text); return err },
			}, nil
		}
		shorter, ok := shortenCallerContext(doc)
		if !ok {
			return bindingReport{}, fmt.Errorf("identity context exceeds its output bound")
		}
		doc = shorter
	}
}

// shortenCallerContext is one step of native presentation::bounded:
// extensions go first, then half the role, then the notes path.
func shortenCallerContext(doc callerContextDocument) (callerContextDocument, bool) {
	doc.Truncated = true
	switch {
	case len(doc.Extensions) > 0:
		doc.Extensions = doc.Extensions[:len(doc.Extensions)-1]
	case doc.Role != nil && *doc.Role != "":
		runes := []rune(*doc.Role)
		shorter := string(runes[:len(runes)/2])
		doc.Role = &shorter
	case len(doc.OpenRequests) > 2:
		// Drop the newest shown request. Its count stays in the last line.
		kept := slices.Clone(doc.OpenRequests)
		doc.OpenRequests = slices.Delete(kept, len(kept)-2, len(kept)-1)
	case doc.NotesPath != nil:
		doc.NotesPath = nil
	default:
		return doc, false
	}
	return doc, true
}

// The encoder measures the same UTF-8 bytes that the shared JSON publisher writes.
func callerContextJSON(value any) string {
	var text bytes.Buffer
	_ = output.EncodeJSON(&text, value, "")
	return text.String()
}

func (doc callerContextDocument) human() string {
	quote := func(text string) string { return strings.TrimSuffix(callerContextJSON(text), "\n") }
	var text strings.Builder
	fmt.Fprintf(&text, "TMT identity: %s (%s)\n", quote(string(doc.Name)), doc.Lifetime)
	if doc.Role != nil {
		fmt.Fprintf(&text, "Role: %s\n", quote(*doc.Role))
	}
	if doc.NotesPath != nil {
		fmt.Fprintf(&text, "Notes path: %s\n", quote(*doc.NotesPath))
	}
	fmt.Fprintf(&text, "Originated X items: %d unacknowledged; %s\n", doc.Originated.Count, doc.Originated.Inspect)
	fmt.Fprintf(&text, "Incoming X items: %d unacknowledged; %s\n", doc.Incoming.Count, doc.Incoming.Inspect)
	text.WriteString(doc.CompactionReminder)
	text.WriteString(strings.Join(doc.OpenRequests, ""))
	for _, extension := range doc.Extensions {
		fmt.Fprintf(&text, "Extension %s (informational): %s\n", extension.Extension, quote(extension.Summary))
	}
	if doc.Truncated {
		text.WriteString("Context shortened to the output limit.\n")
	}
	return text.String()
}
