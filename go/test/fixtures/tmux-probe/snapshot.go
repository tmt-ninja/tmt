package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func localSnapshot(ctx context.Context, client tmux.Client, socket string, ids []string, serverOnly bool) (object, error) {
	serverID, err := client.EnsureServerID(ctx, socket)
	if err != nil {
		return nil, err
	}
	var paneID string
	if len(ids) == 1 {
		paneID = ids[0]
	}
	observation, err := client.Discover(ctx, socket, paneID)
	if err != nil {
		return nil, err
	}
	// An empty filtered result carries no server evidence. Prove the server
	// independently and keep the original scope when selecting the result.
	if paneID != "" && len(observation.Candidates) == 0 {
		observation, err = client.Discover(ctx, socket, "")
		if err != nil {
			return nil, err
		}
	}
	if len(observation.Candidates) == 0 || observation.Candidates[0].Server.ID != serverID {
		return nil, errors.New("tmux snapshot did not confirm the initialized server")
	}
	return snapshot(ctx, client, observation, ids, serverOnly)
}

func snapshot(ctx context.Context, client tmux.Client, observation tmux.DiscoveryObservation, ids []string, serverOnly bool) (object, error) {
	if observation.Truncated || len(observation.Candidates) == 0 {
		return nil, errors.New("tmux inventory did not prove the server")
	}
	panes := make([]object, 0)
	var linked map[string]ports.PaneEvidence
	for _, pane := range observation.Candidates {
		if serverOnly || (len(ids) != 0 && !slices.Contains(ids, pane.Pane.PaneID)) {
			continue
		}
		session, window, index := pane.Session, pane.WindowIndex, pane.PaneIndex
		if pane.Linked {
			// Panes owns linked-pane location selection. Discovery owns
			// incarnation and marker evidence for the same pane.
			if linked == nil {
				all, err := client.Panes(ctx, observation.Socket)
				if err != nil {
					return nil, err
				}
				linked = make(map[string]ports.PaneEvidence, len(all))
				for _, row := range all {
					linked[row.Pane.PaneID] = row
				}
			}
			row, ok := linked[pane.Pane.PaneID]
			if !ok || uint64(row.PID) != pane.Process.PID {
				return nil, errors.New("linked pane changed during inventory")
			}
			session, window, index = row.Session, row.Window, row.PaneIndex
		}
		target := session + ":" + window + "." + index
		panes = append(panes, paneDocument(pane.Pane.PaneID, target, pane.CWD, pane.Command, pane.Process.PID, pane.Marker))
	}
	return object{"server": serverDocument(observation.Candidates[0].Server), "panes": panes}, nil
}

func probe(ctx context.Context, client tmux.Client, socket string, pid uint64, ids []string, serverOnly bool) (object, error) {
	if !serverOnly && len(ids) == 0 {
		observation, err := client.Discover(ctx, socket, "")
		if err == nil {
			document, err := snapshot(ctx, client, observation, nil, false)
			if err != nil {
				return nil, err
			}
			return object{"status": "live", "snapshot": document}, nil
		}
		if !tmux.ProbeFailureIsUnknown(ctx, socket, err) {
			return nil, err
		}
	}
	recorded := core.ServerEvidence{Host: "tmux", Socket: socket, PID: pid}
	found, details, err := client.ProbeBindingsWithPanes(ctx, recorded, ids)
	if tmux.ProbeFailureIsUnknown(ctx, socket, err) {
		return object{"status": "unknown"}, nil
	}
	if err != nil {
		return nil, err
	}
	switch found.State {
	case core.EndpointProbeLive:
		panes := make([]object, 0, len(found.Panes))
		for _, pane := range found.Panes {
			row := details[pane.ID]
			target := row.Session + ":" + row.Window + "." + row.PaneIndex
			panes = append(panes, paneDocument(pane.ID, target, row.CurrentDir, row.Command, pane.PID, pane.Marker))
		}
		return object{"status": "live", "snapshot": object{"server": serverDocument(found.Server), "panes": panes}}, nil
	case core.EndpointProbeDead:
		return object{"status": "dead"}, nil
	default:
		return object{"status": "unknown"}, nil
	}
}

func serverDocument(server core.ServerEvidence) object {
	return object{"serverId": nilUnlessText(server.ID), "socketPath": server.Socket,
		"serverPid": server.PID, "serverStartTime": server.StartTime}
}

func paneDocument(id, target, cwd, command string, pid uint64, marker *core.BindingMarker) object {
	var metadata any
	if marker != nil {
		metadata = object{"name": marker.Name, "canonicalName": marker.CanonicalName,
			"identityId": marker.IdentityID, "bindingId": marker.BindingID, "serverId": marker.ServerID, "panePid": marker.PanePID}
	}
	return object{"id": id, "target": target, "cwd": cwd, "command": command,
		"panePid": pid, "suggestedName": suggestedName(command), "marker": metadata}
}

func suggestedName(command string) any {
	command = strings.ToLower(command)
	words := strings.FieldsFunc(command, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
	for _, name := range drivers.NativeExecutables() {
		if slices.Contains(words, name) {
			return name
		}
		for _, word := range strings.Fields(command) {
			if filepath.Base(word) == name {
				return name
			}
		}
	}
	return nil
}
