package herdr

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const focusRequestID = "tmt-driver-herdr"
const maxFocusReply = 64 * 1024

func focusSocket(socket, target string, until time.Time) *herdrFailure {
	ctx, cancel := context.WithDeadline(context.Background(), until)
	defer cancel()
	if ctx.Err() != nil {
		return unfinished()
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return &herdrFailure{apiCode: "server_not_running", code: driverprotocol.ErrorUnavailable,
			message: fmt.Sprintf("Herdr: could not reach the Herdr socket: %s (server_not_running)", connectErrorText(err))}
	}
	defer conn.Close()
	if conn.SetDeadline(until) != nil {
		return unfinished()
	}
	call := struct {
		ID     string `json:"id"`
		Method string `json:"method"`
		Params struct {
			PaneID string `json:"pane_id"`
		} `json:"params"`
	}{ID: focusRequestID, Method: "pane.focus"}
	call.Params.PaneID = target
	if json.NewEncoder(conn).Encode(call) != nil {
		return unfinished()
	}
	reply, err := bufio.NewReader(io.LimitReader(conn, maxFocusReply)).ReadBytes('\n')
	if err != nil && err != io.EOF {
		return unfinished()
	}
	if len(reply) == 0 || reply[len(reply)-1] != '\n' {
		return malformed("Herdr sent no complete reply")
	}
	doc, failure := jsonDocument(reply)
	if failure != nil {
		return failure
	}
	if field[string](doc, "id") != focusRequestID {
		return malformed("Herdr answered another request")
	}
	if errorBody, ok := doc["error"]; ok {
		if reason := apiFailure(errorBody); reason != nil {
			return reason
		}
		return malformed("Herdr failed without a documented error")
	}
	if _, ok := doc["result"]; !ok {
		return malformed("Herdr returned no result")
	}
	return nil
}

// Rust formats the socket error's ErrorKind rather than its Debug name
// or its path-bearing io::Error.
func connectErrorText(err error) string {
	if sys.SocketConnectionRefused(err) {
		return "connection refused"
	}
	switch sys.IOErrorKind(err) {
	case "NotFound":
		return "entity not found"
	case "PermissionDenied":
		return "permission denied"
	case "NotADirectory":
		return "not a directory"
	case "InvalidInput":
		return "invalid input parameter"
	case "WouldBlock":
		return "operation would block"
	case "Interrupted":
		return "operation interrupted"
	case "TimedOut":
		return "timed out"
	default:
		return "uncategorized error"
	}
}

func (d *driver) Focus(request driverprotocol.Request[driverprotocol.FocusRequest]) (reply driverprotocol.FocusResponse, failure *driverprotocol.DriverError) {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if err := d.validatePane(body.Socket, body.PaneID); err != nil {
		return reply, err
	}
	panes, err := d.list(body.Socket, until)
	if err != nil {
		return reply, err.protocol()
	}
	target := findPane(panes, body.PaneID)
	if target == nil {
		return reply, paneGone()
	}
	for _, pane := range panes {
		if pane.focused {
			reply.Previous = &pane.id
			break
		}
	}
	err = focusSocket(body.Socket, target.target, until)
	if err == nil {
		return reply, nil
	}
	switch err.apiCode {
	case "pane_not_found":
		return driverprotocol.FocusResponse{}, paneGone()
	case "invalid_request", "unknown_method":
		return driverprotocol.FocusResponse{}, driverprotocol.NewDriverError(driverprotocol.ErrorUnsupported, "this Herdr server cannot focus a pane by name")
	default:
		return driverprotocol.FocusResponse{}, err.protocol()
	}
}
