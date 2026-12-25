//go:build darwin || linux

package tmux

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/jsondocument"
	"io"
	"math"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	// OptionNamespace is the selected build’s namespace for tmux user options.
	OptionNamespace = flavor.OptionNamespace
	ServerIDOption  = OptionNamespace + "server-id"
	AgentOption     = OptionNamespace + "agent"
)

const (
	bindingOptionLimit = 32 * 1024
	bindingScopeLimit  = 1024
	bindingFilterLimit = 32 * 1024
)

var bindingServerFormat = fields("socket_path", ServerIDOption, "pid", "start_time")
var bindingFormat = fields("socket_path", ServerIDOption, "pid", "start_time", "pane_id", "pane_pid", AgentOption)

var rawEndpointFormat = strings.Join([]string{
	rawFields(ServerIDOption, "socket_path", "pid", "start_time", "pane_id"),
	"#{session_name}:#{window_index}.#{pane_index}",
	rawFields("pane_current_path", "pane_current_command", "pane_pid", "session_attached",
		"session_name", "window_index", AgentOption),
}, workspaceSessionSeparator)

// ProbeBinding observes only the exact pane on the explicit socket with one
// list-panes filtered to it, as native tmux/mod.rs probe does (one scoped
// read, no re-read), then the pane process's liveness from the runtime. It
// never initializes missing host metadata or treats an unavailable probe as
// loss: a pane the server does not list stays unknown.
func (c Client) ProbeBinding(ctx context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
	scope, filter, ok := bindingPaneScope([]string{pane.PaneID})
	if !ok || len(scope) != 1 {
		return core.EndpointProbe{}, errors.New("invalid tmux pane ID")
	}
	ctx, cancel := context.WithTimeout(ctx, c.several())
	defer cancel()
	text, err := c.run(ctx, pane.Server, evidenceMaxBytes, nil, "list-panes", "-a", "-f", filter, "-F", bindingFormat)
	if err != nil {
		return core.EndpointProbe{}, err
	}
	probe := parseScopedBindingProbe(text, pane.Server, scope)
	if probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 {
		return core.EndpointProbe{}, nil
	}
	observed, err := (runtime.Observer{Process: c.Process}).Observe(ctx, int(probe.Panes[0].PID))
	if err != nil {
		return core.EndpointProbe{}, err
	}
	if observed.State != runtime.Alive && observed.State != runtime.Suspended {
		return core.EndpointProbe{}, nil
	}
	if err := ctx.Err(); err != nil {
		return core.EndpointProbe{}, err
	}
	start := observed.Incarnation.Start
	probe.Panes[0].Incarnation = &start
	return probe, nil
}

// PaneListed reports whether the server lists the exact pane, with one
// list-panes filtered to it (native target_pane reads only the requested
// pane). It writes no metadata.
func (c Client) PaneListed(ctx context.Context, pane ports.PaneRef) (bool, error) {
	scope, filter, ok := bindingPaneScope([]string{pane.PaneID})
	if !ok || len(scope) != 1 {
		return false, errors.New("invalid tmux pane ID")
	}
	ctx, cancel := context.WithTimeout(ctx, c.several())
	defer cancel()
	text, err := c.run(ctx, pane.Server, evidenceMaxBytes, nil, "list-panes", "-a", "-f", filter, "-F", "#{pane_id}")
	if err != nil {
		return false, err
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		if line == pane.PaneID {
			return true, nil
		}
	}
	return false, nil
}

// SnapshotPane is native's endpoint snapshot of one current pane
// (BindingEndpoint::current_snapshot: tmux/mod.rs ensure_server_id_on, then
// one list-panes filtered to the pane), as whoami and unbind observe the
// caller's pane: the server's identity, initialized when missing as native
// does, then the pane's row and its process start. A pane the server does
// not list, or a pane whose process is not alive, stays unknown.
func (c Client) SnapshotPane(ctx context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
	if !validPane(pane.PaneID) {
		return core.EndpointProbe{}, errors.New("invalid tmux pane ID")
	}
	id, err := c.ensureServerID(ctx, pane.Server, nil, true)
	if err != nil {
		return core.EndpointProbe{}, err
	}
	probe, err := c.ProbeBinding(ctx, pane)
	if err != nil || probe.State != core.EndpointProbeLive || probe.Server.ID != id {
		return core.EndpointProbe{}, err
	}
	return probe, nil
}

// MarkedMembers finds the panes of a running server whose mark names a member and
// is exact for this pane and server. A member marked in two panes is left out:
// neither pane is proved. It changes nothing and starts no server.
func (c Client) MarkedMembers(ctx context.Context, socket string) (map[core.IdentityID]string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.several())
	defer cancel()
	text, err := c.run(ctx, socket, evidenceMaxBytes, nil, "list-panes", "-a", "-F", bindingFormat)
	if err != nil {
		return nil, err
	}
	found, twice := make(map[core.IdentityID]string), make(map[core.IdentityID]bool)
	for line := range strings.Lines(text) {
		row, valid := decodeRow(strings.TrimSuffix(line, "\n"), 7)
		if !valid {
			continue
		}
		server, pane, valid := parseBindingRow(row, socket)
		if !valid || pane.Marker == nil || pane.Marker.ServerID != server.ID || pane.Marker.PanePID != pane.PID {
			continue
		}
		id := pane.Marker.IdentityID
		if earlier, known := found[id]; known && earlier != pane.ID {
			twice[id] = true
		}
		found[id] = pane.ID
	}
	for id := range twice {
		delete(found, id)
	}
	return found, nil
}

// ProbeBindings observes one saved server's selected pane IDs without writing
// metadata. A live result is a complete inventory only for those IDs.
func (c Client) ProbeBindings(ctx context.Context, recorded core.ServerEvidence, paneIDs []string) (core.EndpointProbe, error) {
	probe, _, err := c.probeBindings(ctx, recorded, paneIDs, false)
	return probe, err
}

// ProbeBindingsWithPanes is ProbeBindings whose scoped list-panes also reads
// each selected pane's display details, like native tmux probe, whose pane
// observations carry target, cwd and command from its one query. The
// details are nil when that query did not prove a live server.
func (c Client) ProbeBindingsWithPanes(ctx context.Context, recorded core.ServerEvidence, paneIDs []string,
) (core.EndpointProbe, map[string]ports.PaneEvidence, error) {
	return c.probeBindings(ctx, recorded, paneIDs, true)
}

// ObserveBindings is ProbeBindings for a caller that resolves one named
// identity, with the same commands. Native takes that observation through
// current_snapshot (tmux/binding.rs :279-285, tmux/mod.rs observe_snapshot
// :548-570), which has no death probe: a command that fails is the error,
// whatever became of the socket or the recorded server process, and rows
// that cannot be read are an *EvidenceError with native's sentence. A
// refusal native's parser does not have (a row outside the scope or of
// another socket, bytes that are not UTF-8) answers as ProbeBindings does.
func (c Client) ObserveBindings(ctx context.Context, recorded core.ServerEvidence, paneIDs []string) (core.EndpointProbe, error) {
	probe, _, err := c.probeBindingsOnly(ctx, recorded, paneIDs, false, true)
	return probe, err
}

func (c Client) probeBindings(ctx context.Context, recorded core.ServerEvidence, paneIDs []string, withPanes bool,
) (core.EndpointProbe, map[string]ports.PaneEvidence, error) {
	probe, details, err := c.probeBindingsOnly(ctx, recorded, paneIDs, withPanes, false)
	if err != nil || probe.State != core.EndpointProbeLive {
		details = nil
	}
	return probe, details, err
}

func (c Client) probeBindingsOnly(ctx context.Context, recorded core.ServerEvidence, paneIDs []string, withPanes, observe bool,
) (probe core.EndpointProbe, details map[string]ports.PaneEvidence, err error) {
	if recorded.Host != "tmux" || !validSocket(recorded.Socket) || recorded.PID == 0 || recorded.PID > math.MaxInt32 {
		return core.EndpointProbe{}, details, nil
	}
	scope, filter, ok := bindingPaneScope(paneIDs)
	if !ok {
		return core.EndpointProbe{}, details, nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.several())
	defer cancel()

	if len(scope) != 0 {
		var text string
		format := bindingFormat
		if withPanes {
			format += "\t" + paneDetailFormat
		}
		text, err = c.run(ctx, recorded.Socket, evidenceMaxBytes, nil, "list-panes", "-a", "-f", filter, "-F", format)
		if err == nil && missingRows(text, scope) {
			// A busy tmux gives up a format after about 100 ms and takes the filter
			// as false, without an error (#9319). Only a list without a filter
			// proves that a pane is gone.
			text, err = c.run(ctx, recorded.Socket, evidenceMaxBytes, nil, "list-panes", "-a", "-F", format)
			text = scopedRows(text, scope)
		}
		if err == nil && text != "" {
			probe, details = parseScopedBindingRows(text, recorded.Socket, scope, withPanes)
			if probe.State != core.EndpointProbeLive {
				if observe && !withPanes {
					if sentence := scopedBindingRejection(text); sentence != "" {
						return core.EndpointProbe{}, details, &EvidenceError{sentence}
					}
				}
				return absentRecordedServer(ctx, recorded), details, nil
			}
		}
	}
	if err == nil && probe.State != core.EndpointProbeLive {
		var text string
		text, err = c.run(ctx, recorded.Socket, bindingOptionLimit, nil, "display-message", "-p", bindingServerFormat)
		if err == nil {
			row, valid := decodeRow(strings.TrimSuffix(text, "\n"), 4)
			if !valid || !utf8.ValidString(text) {
				if observe {
					if sentence := serverRowRejection(text); sentence != "" {
						return core.EndpointProbe{}, details, &EvidenceError{sentence}
					}
				}
				return absentRecordedServer(ctx, recorded), details, nil
			}
			server, valid := parseBindingServer(row, recorded.Socket)
			if !valid {
				if observe {
					if sentence := serverRowRejection(text); sentence != "" {
						return core.EndpointProbe{}, details, &EvidenceError{sentence}
					}
				}
				return absentRecordedServer(ctx, recorded), details, nil
			}
			probe = core.EndpointProbe{State: core.EndpointProbeLive, Server: server}
		}
	}
	if err != nil {
		// A missing or refusing socket, with the recorded server process
		// gone, proves loss. Preserve other tmux failures (a denied socket,
		// a server that does not answer) so inaccessible evidence never
		// retires a row.
		if !observe && socketServerGone(ctx, recorded.Socket) {
			if dead := absentRecordedServer(ctx, recorded); dead.State == core.EndpointProbeDead {
				return dead, details, nil
			}
		}
		return core.EndpointProbe{}, details, err
	}
	if err := ctx.Err(); err != nil {
		return core.EndpointProbe{}, details, err
	}
	// A different server incarnation is already decisive. A different
	// server marker on the same incarnation is unknown to EvaluateBinding.
	if probe.Server != recorded || len(probe.Panes) == 0 {
		return probe, details, nil
	}
	pids := make([]int, len(probe.Panes))
	for i, pane := range probe.Panes {
		pids[i] = int(pane.PID)
	}
	observer := runtime.Observer{Process: c.Process}
	offset := 0
	for batch := range slices.Chunk(pids, 256) {
		starts, err := observer.ObserveStarts(ctx, batch)
		if err != nil {
			return core.EndpointProbe{}, details, err
		}
		for i, pid := range batch {
			found := starts[pid]
			if !found.Valid() {
				return core.EndpointProbe{}, details, nil
			}
			probe.Panes[offset+i].Incarnation = &found.Start
		}
		offset += len(batch)
	}
	if err := ctx.Err(); err != nil {
		return core.EndpointProbe{}, details, err
	}
	return probe, details, nil
}

// ProbeFailureIsUnknown is native Tmux::probe's rule for a failed scoped
// probe (tmux/mod.rs:644-654): only a cleanup failure or a denied socket is
// an error. Any other failed command (a hidden or unreachable socket, a
// server that does not answer in time) leaves the recorded server unknown,
// which preserves its rows; death was already reported as a probe.
func ProbeFailureIsUnknown(ctx context.Context, socket string, err error) bool {
	if err == nil || errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return false
	}
	// The probe's own command (list-panes) reports a denied socket in the
	// same diagnostic the pane lookup does; it is confirmed the same way.
	var exit *commandExit
	if errors.As(err, &exit) && exit.status > 0 && validSocket(socket) {
		if path, ok := socketConnectDiagnosticPath(exit.diagnostic); ok && path == socket && confirmSocketPermissionDenied(ctx, path) {
			return false
		}
	}
	return true
}

// socketServerGone reports a socket with no server behind it: the path is
// missing, or it is a socket that refuses connections, as one left behind by
// a server that exited without removing it. Any other answer (a denied or
// unreadable path, a dial that times out) is not evidence of loss.
func socketServerGone(ctx context.Context, socket string) bool {
	var dialer net.Dialer
	return socketServerGoneWithDial(ctx, socket, dialer.DialContext)
}

func socketServerGoneWithDial(ctx context.Context, socket string,
	dial func(context.Context, string, string) (net.Conn, error),
) bool {
	info, err := os.Lstat(socket)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil || info.Mode()&os.ModeSocket == 0 || ctx.Err() != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	conn, err := dial(ctx, "unix", socket)
	if err == nil {
		_ = conn.Close()
		return false
	}
	return sys.SocketConnectionRefused(err)
}

func absentRecordedServer(ctx context.Context, recorded core.ServerEvidence) core.EndpointProbe {
	if ctx.Err() == nil && sys.ProcessGone(int(recorded.PID)) {
		return core.EndpointProbe{State: core.EndpointProbeDead, Server: recorded}
	}
	return core.EndpointProbe{}
}

func bindingPaneScope(ids []string) (map[string]bool, string, bool) {
	if len(ids) > bindingScopeLimit {
		return nil, "", false
	}
	scope := make(map[string]bool, len(ids))
	panes := make([]string, 0, len(ids))
	size := 0
	for _, id := range ids {
		if len(id) > bindingFilterLimit || !validPane(id) {
			return nil, "", false
		}
		if scope[id] {
			continue
		}
		size += len(id) + len("#{==:#{pane_id},}") + len("#{||:,}")
		if size > bindingFilterLimit {
			return nil, "", false
		}
		scope[id] = true
		panes = append(panes, id)
	}
	var filter strings.Builder
	if len(panes) != 0 {
		filter.Grow(size)
		appendPaneFilter(&filter, panes)
	}
	return scope, filter.String(), true
}

// rowPane reads the pane of one bindingFormat row, or "" when it has none.
func rowPane(line string) string {
	fields := strings.SplitN(line, "\t", 6)
	if len(fields) < 6 || !validPane(fields[4]) {
		return ""
	}
	return fields[4]
}

// missingRows says that a readable answer, with rows of the scope alone, has no
// row for a pane it was asked for.
func missingRows(text string, scope map[string]bool) bool {
	listed := make(map[string]bool, len(scope))
	for line := range strings.Lines(text) {
		pane := rowPane(line)
		if !scope[pane] {
			return false
		}
		listed[pane] = true
	}
	for pane := range scope {
		if !listed[pane] {
			return true
		}
	}
	return false
}

// scopedRows keeps the rows of the scope. A row without a pane stays too, so an
// answer that cannot be read is refused as evidence and proves no loss.
func scopedRows(text string, scope map[string]bool) string {
	var rows strings.Builder
	for line := range strings.Lines(text) {
		if pane := rowPane(line); pane == "" || scope[pane] {
			rows.WriteString(line)
		}
	}
	return rows.String()
}

func appendPaneFilter(filter *strings.Builder, panes []string) {
	if len(panes) == 1 {
		filter.WriteString(formatEqual("pane_id", panes[0]))
		return
	}
	mid := len(panes) / 2
	filter.WriteString("#{||:")
	appendPaneFilter(filter, panes[:mid])
	filter.WriteByte(',')
	appendPaneFilter(filter, panes[mid:])
	filter.WriteByte('}')
}

// paneDetailFormat is the display half of ProbeBindingsWithPanes's rows, the
// fields Panes reads that the binding half does not already carry.
var paneDetailFormat = fields("session_name", "window_index", "pane_current_command", "pane_current_path",
	"pane_active", "session_attached", "pane_index")

// parseScopedBindingRows parses a scoped list-panes whose rows are the
// binding fields, optionally followed by the pane detail fields. Linked
// appearances of one pane must agree on the binding fields; their details
// may differ by session and window, and an attached one is preferred as in
// Panes. Details that are not valid evidence are dropped, never the probe.
func parseScopedBindingRows(text, socket string, scope map[string]bool, withPanes bool,
) (core.EndpointProbe, map[string]ports.PaneEvidence) {
	if !withPanes {
		return parseScopedBindingProbe(text, socket, scope), nil
	}
	if !utf8.ValidString(text) {
		return core.EndpointProbe{}, nil
	}
	var binding [][]string
	type detail struct {
		pane     ports.PaneEvidence
		attached bool
	}
	details := make(map[string]detail, len(scope))
	validDetails := true
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		row, valid := decodeRow(line, 14)
		if !valid {
			return core.EndpointProbe{}, nil
		}
		binding = append(binding, row[:7])
		paneID, pid := row[4], row[5]
		values := row[7:]
		paneIndex := values[6]
		if !decimal(paneIndex) {
			paneIndex = ""
		}
		parsed, err := strconv.ParseInt(pid, 10, 32)
		if !decimal(values[1]) || !decimal(values[5]) || values[4] != "0" && values[4] != "1" || err != nil || parsed < 1 {
			validDetails = false
			continue
		}
		pane := ports.PaneEvidence{
			Pane: ports.PaneRef{Server: socket, PaneID: paneID}, Session: values[0], Window: values[1],
			PaneIndex: paneIndex, Command: values[2], PID: int(parsed), CurrentDir: values[3], Active: values[4] == "1",
		}
		attached := strings.TrimLeft(values[5], "0") != "" && !isView(pane.Session)
		if previous, found := details[paneID]; !found || attached && !previous.attached || isView(previous.pane.Session) {
			details[paneID] = detail{pane, attached}
		}
	}
	probe := scopedBindingProbe(binding, socket, scope)
	if probe.State != core.EndpointProbeLive || !validDetails {
		return probe, nil
	}
	panes := make(map[string]ports.PaneEvidence, len(details))
	for id, found := range details {
		panes[id] = found.pane
	}
	return probe, panes
}

func parseScopedBindingProbe(text, socket string, scope map[string]bool) core.EndpointProbe {
	if !utf8.ValidString(text) {
		return core.EndpointProbe{}
	}
	var rows [][]string
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		row, valid := decodeRow(line, 7)
		if !valid {
			return core.EndpointProbe{}
		}
		rows = append(rows, row)
	}
	return scopedBindingProbe(rows, socket, scope)
}

// scopedBindingProbe is the row-level core of a scoped binding probe: each
// decoded row is the seven bindingFormat fields; linked appearances of one
// pane must agree exactly, and every row must be in scope on one server.
func scopedBindingProbe(rows [][]string, socket string, scope map[string]bool) core.EndpointProbe {
	probe := core.EndpointProbe{State: core.EndpointProbeLive}
	seen := make(map[string][]string, len(scope))
	for _, row := range rows {
		if len(row) != 7 || !scope[row[4]] {
			return core.EndpointProbe{}
		}
		server, pane, valid := parseBindingRow(row, socket)
		if !valid || probe.Server.PID != 0 && server != probe.Server {
			return core.EndpointProbe{}
		}
		probe.Server = server
		if last, found := seen[pane.ID]; found {
			if !slices.Equal(last, row) {
				return core.EndpointProbe{}
			}
			continue
		}
		seen[pane.ID] = row
		probe.Panes = append(probe.Panes, pane)
	}
	return probe
}

// EvidenceError is native TmuxError::evidence for an observation whose rows
// cannot be read (tmux/evidence.rs): a fixed sentence, never tmux's output.
type EvidenceError struct{ sentence string }

func (e *EvidenceError) Error() string { return e.sentence }

// EvidenceDiagnostic is native TmuxError's Display for an evidence refusal:
// the sentence and a full stop (tmux/mod.rs :228-266, no cause).
func EvidenceDiagnostic(err error) (string, bool) {
	var evidence *EvidenceError
	if !errors.As(err, &evidence) {
		return "", false
	}
	return evidence.sentence + ".", true
}

// Native's sentences, tmux/evidence.rs server :71-97 and parse_snapshot
// :105-160.
const (
	evidenceServerEmpty        = "tmux server evidence is empty"
	evidenceInconsistentServer = "tmux endpoint snapshot contains inconsistent server evidence"
	evidenceIncompletePane     = "tmux endpoint snapshot contains incomplete pane evidence"
	evidenceConflictingPane    = "tmux endpoint snapshot contains conflicting pane evidence"
)

// scopedBindingRejection names, in native's order, why the rows of a scoped
// listing that parseScopedBindingProbe refused are not evidence to native
// either: the server fields of the first row and their agreement on every
// row first, then each row's shape, its pane, and a linked appearance that
// disagrees. It judges the decoded fields by what native accepts, not by
// Go's own admission, and answers "" where native's parser would take the
// rows: a server start that is not a number, a row of another socket or
// outside the scope (native compares those after parsing), more fields
// than the format has, an escape Go's format does not write, or bytes that
// are not UTF-8. Admission itself is unchanged.
func scopedBindingRejection(text string) string {
	if !utf8.ValidString(text) {
		return ""
	}
	var rows [][]string
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		fields, valid := decodeRow(line, strings.Count(line, "\t")+1)
		if !valid {
			return ""
		}
		rows = append(rows, fields)
	}
	first := rows[0]
	if len(first) < 4 {
		return evidenceServerEmpty
	}
	if sentence := serverFieldsRejection(first[:4]); sentence != "" {
		return sentence
	}
	for _, row := range rows {
		if len(row) < 4 || !slices.Equal(row[:4], first[:4]) {
			return evidenceInconsistentServer
		}
	}
	seen := make(map[string][]string, len(rows))
	for _, row := range rows {
		if len(row) < 7 {
			return evidenceInconsistentServer
		}
		if len(row) > 7 {
			return ""
		}
		pid, err := strconv.ParseUint(row[5], 10, 31)
		if !validPane(row[4]) || !decimal(row[5]) || err != nil || pid == 0 {
			return evidenceIncompletePane
		}
		if last, found := seen[row[4]]; found && !slices.Equal(last, row) {
			return evidenceConflictingPane
		}
		seen[row[4]] = row
	}
	return ""
}

// serverRowRejection is the same for the server row read when the scoped
// listing was empty (native server_evidence -> parse_server, which reads
// the first four fields and takes a row that has more).
func serverRowRejection(text string) string {
	if !utf8.ValidString(text) {
		return ""
	}
	line := strings.TrimSuffix(text, "\n")
	fields, valid := decodeRow(line, strings.Count(line, "\t")+1)
	if !valid {
		return ""
	}
	if len(fields) < 4 {
		return evidenceServerEmpty
	}
	return serverFieldsRejection(fields[:4])
}

// serverFieldsRejection is native server (tmux/evidence.rs :71-97) on the
// four server fields, the socket, the server id, its PID and its start
// time: a valid id and a positive PID, a socket and a start that are not
// empty. Native takes any start text; a start Go's own parser refuses for
// not being a number is therefore no native sentence.
func serverFieldsRejection(fields []string) string {
	pid, err := strconv.ParseUint(fields[2], 10, 31)
	if fields[0] == "" || !serverID(fields[1]) || !decimal(fields[2]) || err != nil || pid == 0 || fields[3] == "" {
		return evidenceInconsistentServer
	}
	return ""
}

func parseBindingProbe(text string, pane ports.PaneRef) (core.EndpointProbe, bool) {
	row, ok := decodeRow(strings.TrimSuffix(text, "\n"), 7)
	if !ok || !utf8.ValidString(text) || row[4] != pane.PaneID {
		return core.EndpointProbe{}, false
	}
	server, observed, ok := parseBindingRow(row, pane.Server)
	if !ok {
		return core.EndpointProbe{}, false
	}
	return core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{observed}}, true
}

// rawEndpointBindingFields projects native endpoint_format onto the binding
// row and raw cwd. The final marker can itself contain the field separator.
func rawEndpointBindingFields(row string) ([8]string, bool) {
	raw := strings.SplitN(row, workspaceSessionSeparator, 13)
	if len(raw) != 13 {
		return [8]string{}, false
	}
	window, err := strconv.ParseUint(raw[11], 10, 53)
	if !decimal(raw[11]) || err != nil || !core.ValidJSSafeInteger(window) {
		return [8]string{}, false
	}
	return [8]string{raw[1], raw[0], raw[2], raw[3], raw[4], raw[8], raw[12], raw[6]}, true
}

func parseBindingRow(row []string, socket string) (core.ServerEvidence, core.PaneObservation, bool) {
	server, ok := parseBindingServer(row[:4], socket)
	pid, err := strconv.ParseUint(row[5], 10, 31)
	if !ok || !decimal(row[5]) || err != nil || pid == 0 {
		return core.ServerEvidence{}, core.PaneObservation{}, false
	}
	return server, core.PaneObservation{
		ID: row[4], PID: pid, Marker: bindingMarker(row[6]), MarkerEmpty: row[6] == "",
	}, true
}

func parseBindingServer(row []string, socket string) (core.ServerEvidence, bool) {
	if row[0] != socket || !serverID(row[1]) || !decimal(row[2]) || !decimal(row[3]) {
		return core.ServerEvidence{}, false
	}
	serverPID, serverErr := strconv.ParseUint(row[2], 10, 31)
	start, startErr := strconv.ParseUint(row[3], 10, 64)
	if serverErr != nil || startErr != nil || serverPID == 0 || start == 0 {
		return core.ServerEvidence{}, false
	}
	return core.ServerEvidence{Host: "tmux", ID: row[1], Socket: row[0], PID: serverPID, StartTime: row[3]}, true
}

func serverID(id string) bool {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return false
	}
	raw, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	return err == nil && len(raw) == 16 && raw[6]>>4 == 4 && raw[8]>>6 == 2
}

func bindingMarker(text string) *core.BindingMarker {
	doc := paneMetadata(text)
	var version uint64
	if json.Unmarshal(doc["version"], &version) != nil || version != 1 {
		return nil
	}
	marker := uniqueObject(doc["globalIdentity"])
	var name, canonical, identity, binding, server string
	var pid uint64
	if json.Unmarshal(marker["name"], &name) != nil || name == "" ||
		json.Unmarshal(marker["canonicalName"], &canonical) != nil || canonical == "" ||
		json.Unmarshal(marker["identityId"], &identity) != nil || identity == "" ||
		json.Unmarshal(marker["bindingId"], &binding) != nil || binding == "" ||
		json.Unmarshal(marker["serverId"], &server) != nil || server == "" ||
		json.Unmarshal(marker["panePid"], &pid) != nil || pid == 0 || pid > 9007199254740991 {
		return nil
	}
	return &core.BindingMarker{
		Name: core.Name(name), CanonicalName: canonical, IdentityID: core.IdentityID(identity),
		BindingID: core.BindingID(binding), ServerID: server, PanePID: pid,
	}
}

// paneMetadata is native json_document::parse for the pane metadata option
// (tmux/binding.rs:85, :163, :370, discovery.rs:145, metadata.rs:5): numbers
// read as JavaScript reads them, so "version":1.0 is version 1. Text that is
// not a JSON document keeps its own refusal below.
func paneMetadata(text string) map[string]json.RawMessage {
	if normalized, err := jsondocument.Normalize([]byte(text)); err == nil {
		return uniqueObject(normalized)
	}
	return uniqueObject([]byte(text))
}

func uniqueObject(data []byte) map[string]json.RawMessage {
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	open, err := decoder.Token()
	if err != nil || open != json.Delim('{') {
		return nil
	}
	object := make(map[string]json.RawMessage)
	for decoder.More() {
		key, err := decoder.Token()
		name, ok := key.(string)
		if _, exists := object[name]; err != nil || !ok || exists {
			return nil
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil
		}
		object[name] = value
	}
	close, err := decoder.Token()
	if err != nil || close != json.Delim('}') {
		return nil
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil
	}
	return object
}
