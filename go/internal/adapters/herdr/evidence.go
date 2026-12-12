package herdr

import (
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const maxPanes = 4096

type listedPane struct {
	target  string
	id      string
	cwd     *string
	tokens  object
	focused bool
}

type paneProcess struct {
	shellPID uint64
	command  string
}

func validPID(pid uint64) bool {
	return pid > 0 && pid < 1<<53
}

func boundedText(row object, key string, maxBytes int) *string {
	value := field[*string](row, key)
	if value == nil || *value == "" || len(*value) > maxBytes || strings.ContainsFunc(*value, unicode.IsControl) {
		return nil
	}
	return value
}

func badRequest(message string) *driverprotocol.DriverError {
	return driverprotocol.NewDriverError(driverprotocol.ErrorBadRequest, message)
}

func paneGone() *driverprotocol.DriverError {
	return driverprotocol.NewDriverError(driverprotocol.ErrorNotFound, "the pane is gone")
}

func validSocket(socket string) bool {
	return strings.HasPrefix(socket, "/") && !strings.ContainsFunc(socket, unicode.IsControl)
}

func (d *driver) validatePane(socket, paneID string) *driverprotocol.DriverError {
	if !validSocket(socket) {
		return badRequest("the socket is not an absolute path")
	}
	if !d.grammar.IsPaneID(paneID) {
		return badRequest("the pane ID is not a Herdr terminal ID")
	}
	return nil
}

func (d *driver) decodePane(row object) (*listedPane, *herdrFailure) {
	target := boundedText(row, "pane_id", 256)
	id := boundedText(row, "terminal_id", 256)
	if target == nil || id == nil || !d.grammar.IsTarget(*target) || !d.grammar.IsPaneID(*id) {
		return nil, malformed("Herdr reported an invalid pane")
	}
	cwd := boundedText(row, "foreground_cwd", 4096)
	if cwd == nil {
		cwd = boundedText(row, "cwd", 4096)
	}
	if cwd != nil && !strings.HasPrefix(*cwd, "/") {
		cwd = nil
	}
	return &listedPane{target: *target, id: *id, cwd: cwd, tokens: field[object](row, "tokens"), focused: field[bool](row, "focused")}, nil
}

func (d *driver) list(socket string, until time.Time) ([]listedPane, *herdrFailure) {
	result, err := d.call(socket, until, "pane", "list")
	if err != nil {
		return nil, err
	}
	rows := field[[]jsonRow](result, "panes")
	if rows == nil {
		return nil, malformed("Herdr pane list is malformed")
	}
	panes := make([]listedPane, 0, len(rows))
	ids, targets := make(map[string]bool), make(map[string]bool)
	for _, row := range rows {
		pane, err := d.decodePane(row.row)
		if err != nil {
			return nil, err
		}
		if ids[pane.id] || targets[pane.target] {
			return nil, malformed("Herdr pane list repeats a pane")
		}
		ids[pane.id], targets[pane.target] = true, true
		panes = append(panes, *pane)
	}
	return panes, nil
}

func findPane(panes []listedPane, id string) *listedPane {
	for i := range panes {
		if panes[i].id == id {
			return &panes[i]
		}
	}
	return nil
}

func (d *driver) find(socket, id string, until time.Time) (*listedPane, *herdrFailure) {
	panes, err := d.list(socket, until)
	return findPane(panes, id), err
}

func (d *driver) get(socket, target string, until time.Time) (*listedPane, *herdrFailure) {
	result, err := d.call(socket, until, "pane", "get", target)
	if err != nil {
		if err.apiCode == "pane_not_found" {
			return nil, nil
		}
		return nil, err
	}
	return d.decodePane(field[object](result, "pane"))
}

func (d *driver) processInfo(socket, target string, until time.Time) (*paneProcess, *herdrFailure) {
	result, err := d.call(socket, until, "pane", "process-info", "--pane", target)
	if err != nil {
		if err.apiCode == "pane_not_found" {
			return nil, nil
		}
		return nil, err
	}
	info := field[object](result, "process_info")
	pid := field[uint64](info, "shell_pid")
	if !validPID(pid) {
		return nil, malformed("Herdr pane process evidence is incomplete")
	}
	command := ""
	if foreground := field[[]jsonRow](info, "foreground_processes"); len(foreground) != 0 {
		if name := boundedText(foreground[0].row, "name", 256); name != nil {
			command = *name
		}
	}
	return &paneProcess{shellPID: pid, command: command}, nil
}

// Non-object rows are tolerated by Herdr's value decoder, then judged by
// the operation that reads a field from them.
type jsonRow struct{ row object }

func (r *jsonRow) UnmarshalJSON(data []byte) error {
	r.row, _ = jsonDocument(data)
	return nil
}

func (d *driver) ps(column string, pid uint64, until time.Time) (string, *herdrFailure) {
	out, err := d.run("ps", "LC_ALL=C", until, "-o", column, "-p", strconv.FormatUint(pid, 10))
	if err != nil {
		return "", err
	}
	value := strings.Join(strings.Fields(invoke.LossyUTF8(string(out.Stdout))), " ")
	switch {
	case out.Signal == 0 && out.ExitCode == 0 && value != "" && len(value) <= 256:
		return value, nil
	case out.Signal == 0 && out.ExitCode == 1 && value == "":
		return "", nil
	default:
		return "", malformed("ps returned malformed process evidence")
	}
}

func (d *driver) Caller(request driverprotocol.Request[driverprotocol.CallerRequest]) (reply driverprotocol.CallerResponse, failure *driverprotocol.DriverError) {
	until := deadline(request.DeadlineMs)
	target, socket := request.Body.Env["HERDR_PANE_ID"], request.Body.Env["HERDR_SOCKET_PATH"]
	if !d.grammar.IsTarget(target) || !validSocket(socket) {
		return reply, nil
	}
	selected, err := d.running(socket, until)
	if err != nil || selected == "" {
		return reply, err.protocol()
	}
	pane, err := d.get(selected, target, until)
	if err != nil || pane == nil {
		return reply, err.protocol()
	}
	proc, err := d.processInfo(selected, pane.target, until)
	if err != nil || proc == nil {
		return reply, err.protocol()
	}
	reply.Pane = &driverprotocol.CallerPane{ID: pane.id, Socket: selected, ShellPID: proc.shellPID}
	return reply, nil
}

func (d *driver) Server(request driverprotocol.Request[driverprotocol.ServerRequest]) (reply driverprotocol.ServerResponse, failure *driverprotocol.DriverError) {
	until := deadline(request.DeadlineMs)
	socket := ""
	if request.Body.Socket != nil {
		socket = *request.Body.Socket
		if !validSocket(socket) {
			return reply, badRequest("the socket is not an absolute path")
		}
	}
	selected, err := d.running(socket, until)
	if err != nil || selected == "" {
		return reply, err.protocol()
	}
	panes, err := d.list(selected, until)
	if err != nil {
		return reply, err.protocol()
	}
	for _, pane := range panes {
		proc, err := d.processInfo(selected, pane.target, until)
		if err != nil {
			return reply, err.protocol()
		}
		if proc == nil {
			continue
		}
		parent, err := d.ps("ppid=", proc.shellPID, until)
		if err != nil {
			return reply, err.protocol()
		}
		pid, ok := unsignedText(parent)
		if !ok || pid <= 1 || !validPID(pid) {
			continue
		}
		start, err := d.ps("lstart=", pid, until)
		if err != nil {
			return reply, err.protocol()
		}
		if start != "" {
			reply.Server = &driverprotocol.ServerIncarnation{Socket: selected, PID: pid, StartTime: start}
			break
		}
	}
	return reply, nil
}

func (d *driver) ResolveTarget(request driverprotocol.Request[driverprotocol.ResolveTargetRequest]) (reply driverprotocol.ResolveTargetResponse, failure *driverprotocol.DriverError) {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if !validSocket(body.Socket) {
		return reply, badRequest("the socket is not an absolute path")
	}
	if !d.grammar.IsTarget(body.Target) {
		return reply, badRequest("the target is not a Herdr pane name")
	}
	pane, err := d.get(body.Socket, body.Target, until)
	if pane != nil {
		reply.PaneID = &pane.id
	}
	return reply, err.protocol()
}

func (d *driver) Snapshot(request driverprotocol.Request[driverprotocol.SnapshotRequest]) (reply driverprotocol.SnapshotResponse, failure *driverprotocol.DriverError) {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if !validSocket(body.Socket) {
		return reply, badRequest("the socket is not an absolute path")
	}
	scope := make(map[string]bool)
	if body.Panes != nil {
		if len(*body.Panes) > maxPanes {
			return reply, badRequest("the pane scope is invalid")
		}
		for _, id := range *body.Panes {
			if !d.grammar.IsPaneID(id) {
				return reply, badRequest("the pane scope is invalid")
			}
			scope[id] = true
		}
	}
	panes, err := d.list(body.Socket, until)
	if err != nil {
		return reply, err.protocol()
	}
	selected := make([]listedPane, 0, len(panes))
	for _, pane := range panes {
		if body.Panes == nil || scope[pane.id] {
			selected = append(selected, pane)
		}
	}
	if len(selected) > maxPanes {
		return reply, malformed("Herdr lists more panes than a snapshot holds").protocol()
	}
	reply.Panes = make([]driverprotocol.Pane, 0, len(selected))
	for _, pane := range selected {
		proc, err := d.processInfo(body.Socket, pane.target, until)
		if err != nil {
			return reply, err.protocol()
		}
		if proc != nil {
			reply.Panes = append(reply.Panes, driverprotocol.Pane{
				ID: pane.id, Target: &pane.target, Cwd: pane.cwd, Command: proc.command,
				PanePID: proc.shellPID, Marker: decodeMarker(pane.tokens),
			})
		}
	}
	// Optional agent display comes after all pane evidence.
	if len(reply.Panes) > 0 {
		if rows, err := d.agentRows(body.Socket, until); err == nil {
			for i := range reply.Panes {
				_, name, err := readAgent(rows, reply.Panes[i].ID)
				if err == nil {
					reply.Panes[i].AgentName = name
				}
			}
		}
	}
	return reply, nil
}
