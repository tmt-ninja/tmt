package rex

import (
	"encoding/json"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
)

type rexStatus struct {
	Version  string `json:"version"`
	Sessions *luaList[struct {
		ID    string `json:"session_id"`
		Label string `json:"label"`
	}] `json:"sessions"`
}

// HostStatus reads the local server without attaching to a session.
func (d *driver) HostStatus(request driverprotocol.Request[driverprotocol.HostStatusRequest]) (reply driverprotocol.HostStatusResponse, _ *failure) {
	reply.Sessions = []driverprotocol.HostStatusSession{}
	until := deadline(request.DeadlineMs)
	socket, local, err := chosenSocket(request.Body.Socket)
	if err != nil {
		return reply, err
	}
	if _, reply.Installed = command(); !reply.Installed {
		return reply, nil
	}
	if !local {
		return reply, fail(driverprotocol.ErrorUnavailable, "REX_SERVER names a server on another machine")
	}
	found, err := call[rexStatus](d, socket, until, scriptRequest{Op: "overview"})
	if err != nil && *err != *notRunning() {
		return reply, err
	}
	if err != nil {
		reply.Version = d.installedVersion(until)
		return reply, nil
	}
	if found.Sessions == nil {
		return reply, fail(driverprotocol.ErrorFailed, "Rex did not report sessions")
	}
	reply.Running, reply.Version = true, versionText(found.Version)
	// Leave space for the envelope even when JSON escaping expands a label.
	space := driverprotocol.OpHostStatus.Bounds().MaxOutputBytes - 1024
	for _, session := range *found.Sessions {
		row := driverprotocol.HostStatusSession{ID: plainID(session.ID), Name: displayName(session.Label)}
		raw, _ := json.Marshal(row)
		space -= len(raw) + 1
		if len(reply.Sessions) == driverprotocol.StatusSessionsMax || space < 0 {
			reply.Truncated = true
			break
		}
		reply.Sessions = append(reply.Sessions, row)
	}
	return reply, nil
}

// installedVersion asks the command itself, which needs no server.
func (d *driver) installedVersion(until time.Time) *string {
	var found struct {
		Version string `json:"rex_version"`
	}
	out, err := d.run("", until, nil, "version", "--json")
	if err != nil || json.Unmarshal(out, &found) != nil {
		return nil
	}
	return versionText(found.Version)
}

func versionText(version string) *string {
	if version == "" || !plain(version, 64) {
		return nil
	}
	return &version
}
