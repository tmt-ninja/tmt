package control

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/line"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type Client struct{ Directory string }
type Projection int

const (
	Ordinary Projection = iota
	Machine
	Objects
)

func deadline(ctx context.Context) time.Time {
	end := time.Now().Add(RequestWait)
	if d, ok := ctx.Deadline(); ok && d.Before(end) {
		return d
	}
	return end
}

// dial distinguishes local absence from a peer reporting REMOTE_NOT_RUNNING.
func (c Client) dial(ctx context.Context) (net.Conn, error) {
	path := filepath.Join(c.Directory, Socket)
	if err := privateDirectory(c.Directory); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		var e *remoteprotocol.Error
		if errors.As(err, &e) {
			return nil, e
		}
		return nil, socketError(err)
	}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, socketError(err)
	}
	if !ownedSocket(info) || info.Mode().Perm()&0077 != 0 {
		return nil, unsafeState()
	}
	conn, err := (&net.Dialer{Timeout: RequestWait}).DialContext(ctx, "unix", path)
	if errors.Is(err, os.ErrNotExist) || sys.SocketConnectionRefused(err) {
		return nil, nil
	}
	if err != nil {
		return nil, socketError(err)
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || current.Mode().Perm()&0077 != 0 {
		conn.Close()
		return nil, unsafeState()
	}
	return conn, nil
}

// Connect transfers a private stream to interactive pair and approval clients.
func (c Client) Connect(ctx context.Context) (net.Conn, error) {
	conn, err := c.dial(ctx)
	if conn == nil && err == nil {
		return nil, notRunning()
	}
	return conn, err
}

// Request sends once. A nil answer and nil error mean no listening owner.
// A missing reply after connection is ambiguous and must never trigger resend.
func (c Client) Request(ctx context.Context, request any) (map[string]jsontext.Value, error) {
	conn, err := c.dial(ctx)
	if err != nil || conn == nil {
		return nil, err
	}
	defer conn.Close()
	if err := writeLine(conn, request, deadline(ctx)); err != nil {
		return nil, socketError(err)
	}
	if err := conn.SetReadDeadline(deadline(ctx)); err != nil {
		return nil, socketError(err)
	}
	d, err := readLine(bufio.NewReaderSize(conn, LineBytes+1))
	if err != nil {
		return nil, socketError("missing or invalid control reply; request may have been submitted")
	}
	return checkedReply(d)
}
func checkedReply(d document) (document, error) {
	if body, ok := d["error"]; ok {
		var e document
		if !d.only("error") || json.Unmarshal(body, &e) != nil || !e.only("code", "message") || !strings.HasPrefix(e.text("code"), "REMOTE_") || e["message"].Kind() != '"' {
			return nil, socketError("invalid control error document")
		}
		return nil, remoteprotocol.NewError(e.text("code"), e.text("message"))
	}
	return d, nil
}
func (c Client) operation(ctx context.Context, op string) (document, error) {
	d, err := c.Request(ctx, row{"op": op})
	var e *remoteprotocol.Error
	if errors.As(err, &e) && (e.Code == unsupported || e.Code == "REMOTE_INPUT_INVALID" && e.Message == unknown) {
		return nil, outdated()
	}
	return d, err
}
func validAddress(d document) bool {
	return remoteprotocol.ValidDoorOrigin(d.text("origin")) && remotestore.ValidRoutePrefix(d.text("path"))
}
func validChannels(value jsontext.Value) bool {
	var items []document
	if value.Kind() != '[' || json.Unmarshal(value, &items) != nil {
		return false
	}
	seen := map[string]bool{}
	for _, item := range items {
		name := item.text("extension")
		if !objects.ValidExtension(name) || seen[name] {
			return false
		}
		seen[name] = true
		switch item.text("state") {
		case "ready", "starting":
			if !item.only("extension", "state") {
				return false
			}
		case "unavailable":
			if !item.only("extension", "state", "reason") {
				return false
			}
			switch item.text("reason") {
			case "storage", "setup", "channel-ended", "capacity":
			default:
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (c Client) Status(ctx context.Context, p Projection) (map[string]jsontext.Value, error) {
	var d document
	var err error
	switch p {
	case Ordinary:
		d, err = c.operation(ctx, "status")
	case Machine:
		d, err = c.Request(ctx, row{"op": "status", "machine": true})
	case Objects:
		d, err = c.Request(ctx, row{"op": "status", "objects": true})
	default:
		return nil, invalid()
	}
	if err != nil || d == nil {
		return nil, err
	}
	size := len(d)
	if body, listed := d["origins"]; listed && p == Ordinary {
		var origins []string
		if json.Unmarshal(body, &origins) != nil || len(origins) != 2 || origins[0] != d.text("origin") || !remoteprotocol.NetworkOrigin(origins[1]) {
			return nil, socketError("invalid live status descriptor")
		}
		size--
	}
	if _, told := d["sharing"]; told && p == Ordinary {
		switch line.State(d.text("sharing")) {
		case line.Trying, line.Connected, line.Refused:
			size--
		default:
			return nil, socketError("invalid live status descriptor")
		}
	}
	ok := size == 3
	if p == Machine {
		ok = size == 4 && remoteprotocol.ValidRemoteID(d.text("machineId"))
	}
	if p == Objects {
		ok = size == 4 && validChannels(d["objectChannels"])
	}
	if !ok || string(d["running"]) != "true" || !validAddress(d) {
		return nil, socketError("invalid live status descriptor")
	}
	return d, nil
}
func (c Client) Stop(ctx context.Context) (bool, error) {
	d, err := c.operation(ctx, "stop")
	if err != nil || d == nil {
		return false, err
	}
	if !d.only("stopping") || string(d["stopping"]) != "true" {
		return false, socketError("invalid stop acknowledgment; shutdown may have been requested")
	}
	return true, nil
}

type Snapshot struct {
	Background    bool           `json:"background"`
	WindowID      string         `json:"windowId"`
	Origin        string         `json:"origin"`
	Path          string         `json:"path"`
	Registrations jsontext.Value `json:"registrations"`
	// Network is the open network entry of this run; nil is none.
	Network *door.NetworkBinding `json:"network,omitzero"`
}

func (c Client) RestartSnapshot(ctx context.Context) (*Snapshot, error) {
	d, err := c.operation(ctx, "restart-snapshot")
	if d == nil || err != nil {
		return nil, err
	}
	flag := string(d["background"])
	var network *door.NetworkBinding
	expected := 5
	if raw, open := d["network"]; open {
		expected++
		if json.Unmarshal(raw, &network, json.RejectUnknownMembers(true)) != nil || network == nil || network.Listen == "" || !remoteprotocol.NetworkOrigin(network.PublicOrigin) {
			return nil, socketError("invalid restart snapshot")
		}
	}
	if len(d) != expected || flag != "true" && flag != "false" || !validAddress(d) || !remoteprotocol.CoreID(d.text("windowId")) || d["registrations"].Kind() != '[' {
		return nil, socketError("invalid restart snapshot")
	}
	return &Snapshot{flag == "true", d.text("windowId"), d.text("origin"), d.text("path"), d["registrations"], network}, nil
}
func (c Client) RestartStop(ctx context.Context, id string) (bool, error) {
	var d document
	d, err := c.Request(ctx, row{"op": "restart-stop", "windowId": id})
	if err != nil {
		return false, err
	}
	if d == nil {
		return false, socketError("restart owner disappeared; observe status before retrying")
	}
	flag := string(d["stopping"])
	if !d.only("stopping") || flag != "true" && flag != "false" {
		return false, socketError("invalid restart acknowledgment; observe status before retrying")
	}
	return flag == "true", nil
}
func (c Client) Diagnostics(ctx context.Context, since uint64) (map[string]jsontext.Value, error) {
	d, err := c.Request(ctx, row{"op": "diagnostics", "sinceMs": since})
	if d == nil && err == nil {
		return nil, notRunning()
	}
	return d, err
}
func (c Client) Members(ctx context.Context, op string, input any) (map[string]jsontext.Value, error) {
	switch op {
	case "members.read", "members.mutate", "members.machine.mutate":
	default:
		return nil, invalid()
	}
	d, err := c.Request(ctx, row{"op": op, "input": input})
	var e *remoteprotocol.Error
	if errors.As(err, &e) {
		if e.Code == unsupported {
			return nil, outdated()
		}
		if op != "members.read" && e.Code == "REMOTE_IO" {
			return nil, remoteprotocol.NewError("REMOTE_MEMBER_UNCONFIRMED", "Could not confirm the member change answer. Read tmt remote members before running it again.")
		}
	}
	return d, err
}
