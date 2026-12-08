package cli

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type discoverySource struct {
	Host   string  `json:"host"`
	Socket *string `json:"socket"`
	Status string  `json:"status"`
	Reason *string `json:"reason"`
}

type discoveryRow struct {
	location  discoveryLocation
	Host      string           `json:"host"`
	Socket    *string          `json:"socket"`
	Server    any              `json:"server"`
	Session   *string          `json:"session"`
	Window    *string          `json:"window"`
	Pane      string           `json:"pane"`
	Target    *string          `json:"target"`
	Native    any              `json:"native"`
	Runtime   discoveryRuntime `json:"runtime"`
	Identity  any              `json:"identity"`
	State     string           `json:"state"`
	Reason    *string          `json:"reason"`
	Duplicate bool             `json:"duplicate"`
	Display   discoveryDisplay `json:"display"`
	Adoptable bool             `json:"adoptable"`
	Expect    *string          `json:"expect"`
}

// The nested objects of a row in native row_document's literal order
// (discovery_command.rs :32).
type discoveryRuntime struct {
	Driver        *string `json:"driver"`
	State         string  `json:"state"`
	Reason        string  `json:"reason"`
	RecordedState any     `json:"recordedState"`
}

type discoveryServerDocument struct {
	PID      any `json:"pid"`
	Start    any `json:"start"`
	Identity any `json:"identity"`
}

type discoveryProcessDocument struct {
	PID   any `json:"pid"`
	Start any `json:"start"`
}

type discoveryIdentityDocument struct {
	ID      any `json:"id"`
	Name    any `json:"name"`
	Binding any `json:"binding"`
}

type discoveryDisplay struct {
	Title     string  `json:"title"`
	Command   string  `json:"command"`
	CWD       string  `json:"cwd"`
	Truncated bool    `json:"truncated"`
	AgentName *string `json:"agentName,omitempty"`
}

type discoveryLocation struct {
	host, socket, pane string
}

type discoveryScanFailure struct {
	*output.Failure
	scan discoveryReport
}

func failedDiscoveryScan(report discoveryReport, source discoverySource, failure *output.Failure) discoveryScanFailure {
	source.Status, source.Reason = "unknown", discoveryOptional("cleanup_failed")
	if len(report.Sources) == 0 {
		report.Sources = []discoverySource{source}
	} else {
		report.Sources[0] = source
	}
	report.Candidates = []discoveryRow{}
	report.Truncated = true
	return discoveryScanFailure{Failure: failure, scan: report}
}

type discoveryReport struct {
	Version      int               `json:"version"`
	ObservedAtMs uint64            `json:"observedAtMs"`
	Sources      []discoverySource `json:"sources"`
	Candidates   []discoveryRow    `json:"candidates"`
	Truncated    bool              `json:"truncated"`
}

func (s discoverySource) MarshalJSON() ([]byte, error) {
	return output.Marshal(struct {
		Host   *string `json:"host"`
		Socket *string `json:"socket"`
		Status string  `json:"status"`
		Reason *string `json:"reason"`
	}{discoveryOptional(s.Host), s.Socket, s.Status, s.Reason})
}

func (r discoveryReport) JSON() any                  { return r }
func (r discoveryReport) ExitStatus() int            { return 0 }
func (r discoveryReport) HumanStream() output.Stream { return output.Stdout }

func (r discoveryReport) Human(w io.Writer) error {
	for _, source := range r.Sources {
		// Native prints the socket with a serde_json Value's Debug, which
		// names the variant (discovery_command.rs :331-338).
		socket := "Null"
		if source.Socket != nil {
			socket = "String(" + rustDebugString(*source.Socket) + ")"
		}
		if _, err := fmt.Fprintf(w, "%s on %s: %s\n", rustDebugString(source.Host), socket, source.Status); err != nil {
			return err
		}
	}
	for _, row := range r.Candidates {
		if _, err := fmt.Fprintf(w, "  %s %q: %s\n", row.Pane, row.Display.Title, row.State); err != nil {
			return err
		}
	}
	return nil
}

func (app application) runDiscover(ctx context.Context, root home.Root, inv invocation) output.Report {
	scan := app.scanDiscovery(ctx, root, inv)
	if failed, ok := scan.(discoveryScanFailure); ok {
		return failed.Failure
	}
	return scan
}

func (app application) scanDiscovery(ctx context.Context, root home.Root, inv invocation) output.Report {
	ctx, stop := context.WithTimeout(ctx, 2*time.Second)
	defer stop()
	observedAt := uint64(wallClock{}.NowMs())
	explicit := inv.options["socket"]
	hostName := inv.options["host"]
	selectedSocket := explicit
	report := discoveryReport{Version: 1, ObservedAtMs: observedAt, Candidates: []discoveryRow{}}
	var approvals host.ExternalApprovals
	if hostName != "tmux" && (hostName != "" || explicit == "") {
		approvals = host.ReadExternalApprovals(root)
	}
	var besideTmux *host.DiscoveryRefusal
	if hostName == "" {
		hostName = "tmux"
		if explicit == "" {
			lookup := app.caller.lookup
			var tmuxEnv, pane string
			if lookup != nil {
				tmuxEnv, _ = lookup("TMUX")
				pane, _ = lookup("TMUX_PANE")
			}
			refused, beside := approvals.DiscoveryCallerRefusals(lookup, tmuxEnv != "" || pane != "")
			if len(refused) != 0 {
				for _, source := range refused {
					report.Sources = append(report.Sources, discoveryRefusalSource(source))
					report.Truncated = report.Truncated || source.Status == "unknown"
				}
				return report
			}
			besideTmux = beside
			selection, failure := app.selectExternalFocus(ctx, approvals)
			if failure != nil {
				if failure.Code == "CLEANUP_ERROR" {
					return failedDiscoveryScan(report, discoverySource{}, failure)
				}
				return failure
			}
			if caller := selection.Caller; caller != nil {
				hostName, selectedSocket = caller.Server.Host, caller.Server.Socket
			}
		}
	}
	report.Sources = []discoverySource{{Host: hostName, Socket: discoveryOptional(explicit), Status: "unknown"}}
	if besideTmux != nil {
		report.Sources = append(report.Sources, discoveryRefusalSource(*besideTmux))
	}
	source := &report.Sources[0]
	if hostName != "tmux" {
		return app.discoverExternal(ctx, root, report, selectedSocket, approvals)
	}
	b := newBindingCLI(nil, app.caller.lookup)
	discoverer, ok := b.host.(markedHost)
	socket := b.socket(explicit)
	claim, _ := b.lookup("TMUX")
	_, expectedPID, _, valid := parseTmuxClaim(claim)
	if !ok || explicit == "" && claim != "" && !valid {
		source.Reason, report.Truncated = discoveryOptional("Could not verify the selected tmux server."), true
		return report
	}
	observation, err := discoverer.Discover(ctx, socket, "")
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return failedDiscoveryScan(report, *source, bindingFailure("CLEANUP_ERROR", err.Error(), 1))
	}
	if err != nil {
		reason := err.Error()
		if explicit != "" {
			if _, statErr := os.Lstat(socket); errors.Is(statErr, os.ErrNotExist) {
				source.Status, reason = "offline", "Could not execute tmux operation (tmux exit 1)."
			} else if errors.Is(statErr, os.ErrPermission) {
				source.Status = "permission_denied"
			}
		}
		source.Reason, report.Truncated = discoveryOptional(reason), true
		return report
	}
	if explicit == "" && expectedPID != 0 && len(observation.Candidates) != 0 &&
		observation.Candidates[0].Server.PID != expectedPID {
		source.Reason, report.Truncated = discoveryOptional("Could not verify the selected tmux server."), true
		return report
	}
	source.Status, source.Socket = "ok", &socket
	var page storage.DiscoveryPage
	var readErr error
	if len(observation.Candidates) != 0 && ctx.Err() == nil {
		page, readErr = storage.ReadDiscovery(ctx, root, "tmux", socket)
	}
	candidates := make([]discoveryCandidate, 0, len(observation.Candidates))
	for _, pane := range observation.Candidates {
		candidates = append(candidates, tmuxDiscoveryCandidate(pane))
	}
	return finishDiscovery(report, candidates, page, readErr, observation.Truncated || ctx.Err() != nil)
}

func tmuxDiscoveryCandidate(pane tmux.PaneSnapshot) discoveryCandidate {
	target := pane.Session + ":" + pane.WindowIndex + "." + pane.PaneIndex
	return discoveryCandidate{
		row: discoveryRow{Host: "tmux", Session: &pane.Session, Window: &pane.WindowIndex,
			Pane: pane.Pane.PaneID, Target: &target, Reason: discoveryOptional(pane.Reason), Duplicate: pane.Linked,
			Display: discoveryDisplay{Title: pane.Title, Command: pane.Command, CWD: pane.CWD, Truncated: pane.TextTruncated}},
		fence: discoveryFence{pane.Server, pane.ServerProcess, pane.Process, pane.Marker},
	}
}

func discoveryRefusalSource(source host.DiscoveryRefusal) discoverySource {
	return discoverySource{Host: source.Host, Status: source.Status, Reason: &source.Reason}
}

func (app application) discoverExternal(ctx context.Context, root home.Root, report discoveryReport, socket string, approvals host.ExternalApprovals) output.Report {
	source := &report.Sources[0]
	if !hostgrammar.ValidName(source.Host) {
		source.Status, source.Reason = "unsupported", discoveryOptional("driver_not_approved")
		return report
	}
	runner := process.Runner{}
	if socket == "" && app.caller.lookup != nil {
		callerCtx, cancel := context.WithTimeout(ctx, time.Second)
		caller, err := approvals.ObserveFocusCaller(callerCtx, runner, core.ServerEvidence{Host: source.Host}, os.Getpid(),
			func(key string) (string, bool) {
				value, ok := app.caller.lookup(key)
				return value, ok && value != ""
			})
		cancel()
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return failedDiscoveryScan(report, *source, bindingFailure("CLEANUP_ERROR", err.Error(), 1))
		}
		if caller != nil {
			socket = caller.Server.Socket
		}
	}
	observation, err := approvals.Discover(ctx, runner, source.Host, socket, "")
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return failedDiscoveryScan(report, *source, bindingFailure("CLEANUP_ERROR", err.Error(), 1))
	}
	if err != nil {
		source.Reason, report.Truncated = discoveryOptional(err.Error()), true
		return report
	}
	source.Status, source.Reason = observation.Source, discoveryOptional(observation.Reason)
	source.Socket = discoveryOptional(observation.Socket)
	switch source.Status {
	case "unknown":
		report.Truncated = true
		return report
	case "unsupported":
		if observation.Reason == "driver_lacks_inventory" {
			source.Socket = &observation.Socket
		}
		return report
	case "offline", "ok":
		source.Socket = &observation.Socket
	}
	server := core.ServerEvidence{
		Host: source.Host, Socket: observation.Socket, PID: observation.Server.PID, StartTime: observation.Server.StartIdentity,
	}
	var page storage.DiscoveryPage
	var readErr error
	if len(observation.Candidates) != 0 && ctx.Err() == nil {
		if observation.Server.StartIdentity == "" || !slices.ContainsFunc(observation.Candidates, func(pane host.ExternalPane) bool {
			return pane.Process.StartIdentity != ""
		}) {
			page, readErr = storage.ReadDiscovery(ctx, root, server.Host, server.Socket)
		} else {
			page, readErr = storage.ReadExternalDiscovery(ctx, root, server)
			if page.ServerID != nil {
				server.ID = *page.ServerID
			}
		}
	}
	candidates := make([]discoveryCandidate, 0, len(observation.Candidates))
	for _, pane := range observation.Candidates {
		candidates = append(candidates, discoveryCandidate{
			row: discoveryRow{Host: source.Host, Pane: pane.ID, Target: pane.Target, Reason: discoveryOptional(pane.Reason),
				Display: discoveryDisplay{Command: pane.Command, CWD: pane.CWD, Truncated: pane.TextTruncated, AgentName: pane.AgentName}},
			fence: discoveryFence{server, observation.Server, pane.Process, pane.Marker},
		})
	}
	return finishDiscovery(report, candidates, page, readErr, observation.Truncated || ctx.Err() != nil)
}

type discoveryCandidate struct {
	row   discoveryRow
	fence discoveryFence
}

type discoveryFence struct {
	server        core.ServerEvidence
	serverProcess core.ProcessIncarnation
	process       core.ProcessIncarnation
	marker        *core.BindingMarker
}

func finishDiscovery(report discoveryReport, candidates []discoveryCandidate, page storage.DiscoveryPage,
	readErr error, truncated bool,
) discoveryReport {
	source := &report.Sources[0]
	if readErr != nil {
		source.Status, source.Reason = "unknown", discoveryOptional(readErr.Error())
	}
	report.Truncated = truncated || page.Truncated
	owners := make(map[string][]storage.DiscoveryEntry)
	for _, row := range page.Entries {
		owners[row.Binding.PaneID] = append(owners[row.Binding.PaneID], row)
	}
	bytes := 1024
	for _, candidate := range candidates {
		row := classifyDiscovery(candidate, owners[candidate.row.Pane])
		if readErr != nil {
			row.Reason, row.Adoptable, row.Expect = discoveryOptional("storage_unknown"), false, nil
		}
		encoded, _ := output.Marshal(row)
		bytes += len(encoded) + 1
		if bytes > 1024*1024 {
			report.Truncated = true
			break
		}
		report.Candidates = append(report.Candidates, row)
	}
	if report.Truncated {
		source.Reason = discoveryOptional("scan_limit")
		for i := range report.Candidates {
			row := &report.Candidates[i]
			row.Reason, row.Adoptable, row.Expect = discoveryOptional("scan_truncated"), false, nil
		}
	}
	return report
}

func classifyDiscovery(candidate discoveryCandidate, owners []storage.DiscoveryEntry) discoveryRow {
	row, fence := candidate.row, candidate.fence
	row.location = discoveryLocation{row.Host, fence.server.Socket, row.Pane}
	row.State = "unknown"
	row.Runtime = discoveryRuntime{State: "unknown", Reason: "executable_hint_is_advisory"}
	fenced := fence.serverProcess.StartIdentity != "" && fence.process.StartIdentity != ""
	driver := discoveryDriver(row.Display.Command)
	if fenced {
		row.Socket = &fence.server.Socket
		row.Server = discoveryServerDocument{fence.serverProcess.PID, fence.serverProcess.StartIdentity,
			discoveryOptional(fence.server.ID)}
		row.Native = discoveryProcessDocument{fence.process.PID, fence.process.StartIdentity}
		row.Runtime.Driver = discoveryOptional(driver)
	}
	switch {
	case len(owners) > 1:
		row.State, row.Reason, row.Duplicate = "duplicate", discoveryOptional("conflicting_bindings"), true
	case len(owners) == 1 && fenced:
		owner := owners[0]
		probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: fence.server, Panes: []core.PaneObservation{{
			ID: row.Pane, PID: fence.process.PID, Incarnation: &fence.process.StartIdentity, Marker: fence.marker,
		}}}
		state, _ := core.EvaluateBinding(owner.Identity, &owner.Binding, probe)
		if state == core.BindingActive {
			row.State = "known"
			row.Identity = discoveryOwnerDocument(owner.Identity.ID, owner.Identity.Name, owner.Binding.ID)
			row.Runtime.RecordedState = owner.Binding.Session.RuntimeState
		} else {
			row.State, row.Reason = "stale", discoveryOptional("stored_binding_stale")
		}
	case len(owners) == 0 && fenced && fence.marker != nil:
		row.State, row.Reason = "hook_only", discoveryOptional("unverified_marker")
	}
	if fenced && row.Reason == nil {
		row.Adoptable, row.Expect = true, discoveryOptional(discoveryDigest(fence, row.Pane, driver))
	}
	return row
}

// discoveryOwnerDocument is a known row's identity member.
func discoveryOwnerDocument(id, name, binding any) any {
	return discoveryIdentityDocument{id, name, binding}
}

func discoveryOptional(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func discoveryDriver(command string) string {
	command = strings.ToLower(command)
	words := strings.FieldsFunc(command, func(ch rune) bool {
		return !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9')
	})
	executables := strings.Fields(command)
	for _, name := range nativeRunProviders {
		if slices.Contains(words, name) || slices.ContainsFunc(executables, func(executable string) bool {
			return executable[strings.LastIndexByte(executable, '/')+1:] == name
		}) {
			return name
		}
	}
	return ""
}

func discoveryDigest(fence discoveryFence, pane, driver string) string {
	fields := []string{fence.server.Host, fence.server.Socket, strconv.FormatUint(fence.serverProcess.PID, 10),
		fence.serverProcess.StartIdentity, fence.server.StartTime, pane,
		strconv.FormatUint(fence.process.PID, 10), fence.process.StartIdentity, driver}
	if marker := fence.marker; marker != nil {
		fields = append(fields, string(marker.IdentityID), string(marker.BindingID), marker.ServerID, strconv.FormatUint(marker.PanePID, 10))
	}
	var payload []byte
	for _, field := range fields {
		payload = binary.BigEndian.AppendUint64(payload, uint64(len(field)))
		payload = append(payload, field...)
	}
	input := binary.BigEndian.AppendUint64([]byte("tmt-discovery-v1\x00"), uint64(len(payload)))
	sum := sha256.Sum256(append(input, payload...))
	return hex.EncodeToString(sum[:])
}

// rustDebugString is Rust's Debug of a str (char::escape_debug): the quote
// and the backslash escaped, the short forms for tab, return, newline and
// NUL, and any other character that is not printable as \u{hex}. A printable
// character stays as it is, and a byte that is not UTF-8 is U+FFFD, as in
// the String native holds. Printable is Go's unicode.IsPrint here: Rust's
// own table, and its escaping of a combining mark, are not reproduced, so
// the text is exact for the paths and names that occur and may differ for an
// exotic character.
func rustDebugString(text string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, char := range text {
		switch char {
		case 0:
			out.WriteString(`\0`)
		case '\t':
			out.WriteString(`\t`)
		case '\r':
			out.WriteString(`\r`)
		case '\n':
			out.WriteString(`\n`)
		case '"', '\\':
			out.WriteByte('\\')
			out.WriteRune(char)
		default:
			if unicode.IsPrint(char) {
				out.WriteRune(char)
			} else {
				fmt.Fprintf(&out, "\\u{%x}", char)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}
