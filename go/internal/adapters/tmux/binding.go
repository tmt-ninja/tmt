//go:build darwin || linux

package tmux

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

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

// ProbeBinding observes only the exact pane on the explicit socket. It never
// initializes missing host metadata or treats an unavailable probe as loss.
func (c Client) ProbeBinding(ctx context.Context, pane ports.PaneRef) (core.EndpointProbe, error) {
	if !validPane(pane.PaneID) {
		return core.EndpointProbe{}, errors.New("invalid tmux pane ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	read := func() (string, error) {
		return c.run(ctx, pane.Server, bindingOptionLimit, nil, "display-message", "-p", "-t", pane.PaneID, bindingFormat)
	}
	text, err := read()
	if err != nil {
		return core.EndpointProbe{}, err
	}
	probe, ok := parseBindingProbe(text, pane)
	if !ok {
		return core.EndpointProbe{}, nil
	}

	observed, err := (runtime.Observer{Process: c.Process}).Observe(ctx, int(probe.Panes[0].PID))
	if err != nil {
		return core.EndpointProbe{}, err
	}
	if observed.State != runtime.Alive && observed.State != runtime.Suspended {
		return core.EndpointProbe{}, nil
	}
	// The process observation must still correspond to the same host snapshot.
	fresh, err := read()
	if err != nil {
		return core.EndpointProbe{}, err
	}
	if fresh != text || ctx.Err() != nil {
		return core.EndpointProbe{}, ctx.Err()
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
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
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
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	id, err := c.ensureServerID(ctx, pane.Server, nil)
	if err != nil {
		return core.EndpointProbe{}, err
	}
	scope, filter, ok := bindingPaneScope([]string{pane.PaneID})
	if !ok {
		return core.EndpointProbe{}, errors.New("invalid tmux pane ID")
	}
	text, err := c.run(ctx, pane.Server, evidenceMaxBytes, nil, "list-panes", "-a", "-f", filter, "-F", bindingFormat)
	if err != nil {
		return core.EndpointProbe{}, err
	}
	probe := parseScopedBindingProbe(text, pane.Server, scope)
	if probe.State != core.EndpointProbeLive || len(probe.Panes) != 1 || probe.Server.ID != id {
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

// ProbeBindings observes one saved server's selected pane IDs without writing
// metadata. A live result is a complete inventory only for those IDs.
func (c Client) ProbeBindings(ctx context.Context, recorded core.ServerEvidence, paneIDs []string) (core.EndpointProbe, error) {
	if recorded.Host != "tmux" || !validSocket(recorded.Socket) || recorded.PID == 0 || recorded.PID > math.MaxInt32 {
		return core.EndpointProbe{}, nil
	}
	scope, filter, ok := bindingPaneScope(paneIDs)
	if !ok {
		return core.EndpointProbe{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var probe core.EndpointProbe
	var err error
	if len(scope) != 0 {
		var text string
		text, err = c.run(ctx, recorded.Socket, evidenceMaxBytes, nil, "list-panes", "-a", "-f", filter, "-F", bindingFormat)
		if err == nil && text != "" {
			probe = parseScopedBindingProbe(text, recorded.Socket, scope)
			if probe.State != core.EndpointProbeLive {
				return absentRecordedServer(ctx, recorded), nil
			}
		}
	}
	if err == nil && probe.State != core.EndpointProbeLive {
		var text string
		text, err = c.run(ctx, recorded.Socket, bindingOptionLimit, nil, "display-message", "-p", bindingServerFormat)
		if err == nil {
			row, valid := decodeRow(strings.TrimSuffix(text, "\n"), 4)
			if !valid || !utf8.ValidString(text) {
				return absentRecordedServer(ctx, recorded), nil
			}
			server, valid := parseBindingServer(row, recorded.Socket)
			if !valid {
				return absentRecordedServer(ctx, recorded), nil
			}
			probe = core.EndpointProbe{State: core.EndpointProbeLive, Server: server}
		}
	}
	if err != nil {
		// A missing socket and ESRCH independently prove loss. Preserve
		// other tmux failures so inaccessible evidence never retires a row.
		if _, socketErr := os.Lstat(recorded.Socket); errors.Is(socketErr, os.ErrNotExist) {
			if dead := absentRecordedServer(ctx, recorded); dead.State == core.EndpointProbeDead {
				return dead, nil
			}
		}
		return core.EndpointProbe{}, err
	}
	if err := ctx.Err(); err != nil {
		return core.EndpointProbe{}, err
	}
	// A different server incarnation is already decisive. A different
	// server marker on the same incarnation is unknown to EvaluateBinding.
	if probe.Server != recorded || len(probe.Panes) == 0 {
		return probe, nil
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
			return core.EndpointProbe{}, err
		}
		for i, pid := range batch {
			found := starts[pid]
			if !found.Valid() {
				return core.EndpointProbe{}, nil
			}
			probe.Panes[offset+i].Incarnation = &found.Start
		}
		offset += len(batch)
	}
	if err := ctx.Err(); err != nil {
		return core.EndpointProbe{}, err
	}
	return probe, nil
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

func parseScopedBindingProbe(text, socket string, scope map[string]bool) core.EndpointProbe {
	if !utf8.ValidString(text) {
		return core.EndpointProbe{}
	}
	probe := core.EndpointProbe{State: core.EndpointProbeLive}
	rows := make(map[string]string, len(scope))
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		row, valid := decodeRow(line, 7)
		if !valid || !scope[row[4]] {
			return core.EndpointProbe{}
		}
		server, pane, valid := parseBindingRow(row, socket)
		if !valid || probe.Server.PID != 0 && server != probe.Server {
			return core.EndpointProbe{}
		}
		probe.Server = server
		if last, found := rows[pane.ID]; found {
			if last != line {
				return core.EndpointProbe{}
			}
			continue
		}
		rows[pane.ID] = line
		probe.Panes = append(probe.Panes, pane)
	}
	return probe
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
	doc := uniqueObject([]byte(text))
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
