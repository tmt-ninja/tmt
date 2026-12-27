package rex

import (
	"encoding/json"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const (
	maxPanes = 4096
	// captureLimit leaves room for JSON escaping within the 1 MiB answer.
	captureLimit = 480 * 1024
)

type rexProcess struct {
	PID  uint64 `json:"pid"`
	Name string `json:"name"`
	Cwd  string `json:"cwd"`
}

type rexBlock struct {
	ID      string `json:"id"`
	Process struct {
		Child      *rexProcess     `json:"child"`
		Foreground *rexProcess     `json:"foreground"`
		LastExit   json.RawMessage `json:"last_exit"`
	} `json:"process"`
}

type rexSnapshot struct {
	Status struct {
		InstanceID string `json:"instance_id"`
	} `json:"status"`
	// Lua encodes an empty list as an object.
	Blocks luaList[rexBlock] `json:"blocks"`
}

type luaList[T any] []T

func (l *luaList[T]) UnmarshalJSON(data []byte) error {
	if string(data) == "{}" {
		*l = nil
		return nil
	}
	return json.Unmarshal(data, (*[]T)(l))
}

func validPID(pid uint64) bool { return pid > 0 && pid < 1<<53 }

func plain(value string, maxBytes int) bool {
	return len(value) <= maxBytes && utf8.ValidString(value) && !strings.ContainsFunc(value, unicode.IsControl)
}

func badRequest(message string) *failure { return fail(driverprotocol.ErrorBadRequest, message) }

func (d *driver) block(socket, pane string) (string, *failure) {
	if !validSocket(socket) {
		return "", badRequest("the socket is not an absolute path")
	}
	if !d.grammar.IsPaneID(pane) {
		return "", badRequest("the pane ID is not a Rex pane")
	}
	block, ok := blockID(pane)
	if !ok {
		return "", fail(driverprotocol.ErrorNotFound, "the pane is gone")
	}
	return block, nil
}

func (d *driver) snapshot(socket string, blocks *[]string, until time.Time) (rexSnapshot, *failure) {
	return call[rexSnapshot](d, socket, until, scriptRequest{Op: "snapshot", Blocks: blocks})
}

// pane reads one block's evidence. A block whose program has ended is no pane.
func (b rexBlock) pane() (*driverprotocol.Pane, *failure) {
	id, ok := paneID(b.ID)
	if !ok {
		return nil, fail(driverprotocol.ErrorFailed, "Rex reported an invalid block")
	}
	if b.Process.Child == nil || !validPID(b.Process.Child.PID) {
		if len(b.Process.LastExit) != 0 && string(b.Process.LastExit) != "null" {
			return nil, nil
		}
		return nil, fail(driverprotocol.ErrorFailed, "Rex reported no process for a pane")
	}
	pane := &driverprotocol.Pane{ID: id, PanePID: b.Process.Child.PID}
	shown := b.Process.Foreground
	if shown == nil {
		shown = b.Process.Child
	}
	if plain(shown.Name, 256) {
		pane.Command = shown.Name
	}
	if strings.HasPrefix(shown.Cwd, "/") && plain(shown.Cwd, 4096) {
		pane.Cwd = &shown.Cwd
	}
	return pane, nil
}

func (d *driver) Caller(request driverprotocol.Request[driverprotocol.CallerRequest]) (reply driverprotocol.CallerResponse, _ *failure) {
	until := deadline(request.DeadlineMs)
	block := request.Body.Env["REX_BLOCK"]
	if _, ok := paneID(block); !ok {
		return reply, nil
	}
	socket := ""
	if server := request.Body.Env["REX_SERVER"]; server != "" {
		var local bool
		if socket, local = localSocket(server); !local {
			return reply, nil
		}
	} else {
		// A Rex server that was not started through its own start command, such
		// as one a service manager runs, does not name itself in its panes.
		found, err := d.server("", until)
		if err != nil || found == nil {
			return reply, err
		}
		socket = found.Socket
	}
	found, err := d.snapshot(socket, &[]string{block}, until)
	if err != nil {
		// A server that has ended holds no pane: the variables outlived it,
		// as in a tmux server that was started from Rex.
		if *err == *notRunning() {
			return reply, nil
		}
		return reply, err
	}
	for _, row := range found.Blocks {
		pane, err := row.pane()
		if err != nil {
			return reply, err
		}
		if pane != nil && row.ID == block {
			reply.Pane = &driverprotocol.CallerPane{ID: pane.ID, Socket: socket, ShellPID: pane.PanePID}
		}
	}
	return reply, nil
}

func (d *driver) Server(request driverprotocol.Request[driverprotocol.ServerRequest]) (reply driverprotocol.ServerResponse, _ *failure) {
	socket, local, err := chosenSocket(request.Body.Socket)
	if err != nil || !local {
		return reply, err
	}
	found, err := d.server(socket, deadline(request.DeadlineMs))
	reply.Server = found
	return reply, err
}

// chosenSocket is the named socket, or the one in the caller's environment, or
// "" for the user's default server. A server on another machine is not local.
func chosenSocket(named *string) (socket string, local bool, _ *failure) {
	if named != nil {
		if !validSocket(*named) {
			return "", false, badRequest("the socket is not an absolute path")
		}
		return *named, true, nil
	}
	if inherited, present := invoke.LookupEnv("REX_SERVER"); present {
		socket, local = localSocket(inherited)
		return socket, local, nil
	}
	return "", true, nil
}

// server reads one server, the user's default for "", or nil when none runs.
func (d *driver) server(socket string, until time.Time) (*driverprotocol.ServerIncarnation, *failure) {
	out, err := d.run(socket, until, nil, "server", "status", "--json")
	if err != nil {
		if *err == *notRunning() {
			return nil, nil
		}
		return nil, err
	}
	var status struct {
		Endpoint  string `json:"endpoint"`
		PID       uint64 `json:"pid"`
		StartedAt string `json:"started_at"`
	}
	if json.Unmarshal(out, &status) != nil {
		return nil, fail(driverprotocol.ErrorFailed, "Rex returned a malformed answer")
	}
	selected, local := localSocket(status.Endpoint)
	if !local || socket != "" && selected != socket || !validPID(status.PID) ||
		status.StartedAt == "" || !plain(status.StartedAt, 64) {
		return nil, fail(driverprotocol.ErrorFailed, "Rex did not report its local server")
	}
	return &driverprotocol.ServerIncarnation{Socket: selected, PID: status.PID, StartTime: status.StartedAt}, nil
}

func (d *driver) Snapshot(request driverprotocol.Request[driverprotocol.SnapshotRequest]) (reply driverprotocol.SnapshotResponse, _ *failure) {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if !validSocket(body.Socket) {
		return reply, badRequest("the socket is not an absolute path")
	}
	var scope *[]string
	if body.Panes != nil {
		if len(*body.Panes) > maxPanes {
			return reply, badRequest("the pane scope is invalid")
		}
		blocks := make([]string, 0, len(*body.Panes))
		for _, id := range *body.Panes {
			if !d.grammar.IsPaneID(id) {
				return reply, badRequest("the pane scope is invalid")
			}
			if block, ok := blockID(id); ok {
				blocks = append(blocks, block)
			}
		}
		scope = &blocks
	}
	found, err := d.snapshot(body.Socket, scope, until)
	if err != nil {
		return reply, err
	}
	if len(found.Blocks) > maxPanes {
		return reply, fail(driverprotocol.ErrorFailed, "Rex lists more panes than a snapshot holds")
	}
	marks, err := readMarks(request.StateDir)
	if err != nil {
		return reply, err
	}
	reply.Panes = make([]driverprotocol.Pane, 0, len(found.Blocks))
	for _, row := range found.Blocks {
		pane, err := row.pane()
		if err != nil {
			return reply, err
		}
		if pane == nil {
			continue
		}
		mark, err := marks.of(found.Status.InstanceID, row.ID, pane.PanePID)
		if err != nil {
			return reply, err
		}
		if mark != nil {
			pane.Marker, pane.OpenedByTMT = mark.Marker, mark.Opened
		}
		reply.Panes = append(reply.Panes, *pane)
	}
	return reply, nil
}

func (d *driver) Capture(request driverprotocol.Request[driverprotocol.CaptureRequest]) (reply driverprotocol.CaptureResponse, _ *failure) {
	until := deadline(request.DeadlineMs)
	block, err := d.block(request.Body.Socket, request.Body.PaneID)
	if err != nil {
		return reply, err
	}
	got, err := call[struct {
		Rows int    `json:"rows"`
		Text string `json:"text"`
	}](d, request.Body.Socket, until, scriptRequest{Op: "capture", Block: block, Limit: captureLimit})
	if err != nil {
		return reply, err
	}
	lines := int(min(request.Body.Lines, 1<<30))
	if lines == 0 {
		// Rex returns the screen after its scrollback and names only the height.
		lines = got.Rows
	}
	reply.Text = lastLines(invoke.LossyUTF8(got.Text), lines)
	return reply, nil
}

func lastLines(text string, count int) string {
	end := len(strings.TrimSuffix(text, "\n"))
	start := end
	for range count {
		start = strings.LastIndexByte(text[:start], '\n')
		if start < 0 {
			return text
		}
	}
	return text[start+1:]
}

func (d *driver) Input(request driverprotocol.Request[driverprotocol.InputRequest]) *failure {
	until := deadline(request.DeadlineMs)
	block, err := d.block(request.Body.Socket, request.Body.PaneID)
	if err != nil {
		return err
	}
	_, err = call[struct{}](d, request.Body.Socket, until,
		scriptRequest{Op: "input", Block: block, Text: request.Body.Text, Enter: request.Body.Enter})
	return err
}

func (d *driver) Focus(request driverprotocol.Request[driverprotocol.FocusRequest]) (reply driverprotocol.FocusResponse, _ *failure) {
	until := deadline(request.DeadlineMs)
	block, err := d.block(request.Body.Socket, request.Body.PaneID)
	if err != nil {
		return reply, err
	}
	// Rex shows another session only through its app, so the caller's own
	// block, when it is on this server, decides which session is on screen.
	caller := ""
	if server, _ := invoke.LookupEnv("REX_SERVER"); server != "" {
		if socket, local := localSocket(server); local && socket == request.Body.Socket {
			caller, _ = invoke.LookupEnv("REX_BLOCK")
		}
	}
	got, err := call[struct {
		Previous string `json:"previous"`
	}](d, request.Body.Socket, until, scriptRequest{Op: "focus", Block: block, Caller: caller})
	if err != nil {
		return reply, err
	}
	if id, ok := paneID(got.Previous); ok {
		reply.Previous = &id
	}
	return reply, nil
}
