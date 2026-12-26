package rex

import (
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
)

type viewBlock struct {
	ID        string `json:"block_id"`
	Creator   string `json:"creator_name"`
	Host      string `json:"host_id"`
	Placement string `json:"placement"`
}

type viewNode struct {
	Block string `json:"block_id"`
	Split *struct {
		Before    viewNode `json:"before"`
		After     viewNode `json:"after"`
		Direction string   `json:"direction"`
		Ratio     float64  `json:"ratio"`
	} `json:"split"`
}

type viewWindow struct {
	ID      string `json:"window_id"`
	Label   string `json:"label"`
	Focused string `json:"focused_block_id"`
	Zoomed  string `json:"tiled_zoomed_block_id"`
	// From back to front; the first is the tiled one.
	Layers luaList[struct {
		Kind   string    `json:"kind"`
		Layout *viewNode `json:"layout"`
	}] `json:"layers"`
}

type rexLayout struct {
	Status struct {
		HostID string `json:"host_id"`
	} `json:"status"`
	Creator  string `json:"creator"`
	Sessions luaList[struct {
		ID   string `json:"id"`
		View struct {
			Label   string              `json:"label"`
			Active  string              `json:"active_window_id"`
			Windows luaList[viewWindow] `json:"windows"`
		} `json:"view"`
		Blocks luaList[viewBlock] `json:"blocks"`
	}] `json:"sessions"`
}

func (d *driver) Layout(request driverprotocol.Request[driverprotocol.LayoutRequest]) (reply driverprotocol.LayoutResponse, _ *failure) {
	if !validSocket(request.Body.Socket) {
		return reply, badRequest("the socket is not an absolute path")
	}
	found, err := call[rexLayout](d, request.Body.Socket, deadline(request.DeadlineMs), scriptRequest{Op: "layout"})
	if err != nil {
		return reply, err
	}
	return found.answer()
}

func (l rexLayout) answer() (reply driverprotocol.LayoutResponse, _ *failure) {
	if l.Status.HostID == "" {
		return reply, fail(driverprotocol.ErrorFailed, "Rex did not name its server")
	}
	// Rex keeps its host ID and its block IDs, which are UUIDs, over a restart.
	reply.ServerID = &l.Status.HostID
	reply.Sessions = make([]driverprotocol.LayoutSession, 0, len(l.Sessions))
	for _, found := range l.Sessions {
		terminals := make(map[string]string, len(found.Blocks))
		for _, block := range found.Blocks {
			if block.Creator != l.Creator || block.Host != l.Status.HostID {
				continue
			}
			id, ok := paneID(block.ID)
			if !ok {
				return reply, fail(driverprotocol.ErrorFailed, "Rex reported an invalid block")
			}
			terminals[block.ID] = id
		}
		session := driverprotocol.LayoutSession{ID: plainID(found.ID), Name: displayName(found.View.Label), Windows: []driverprotocol.LayoutWindow{}}
		placed := make(map[string]bool)
		for _, shown := range found.View.Windows {
			window, holds := shown.window(terminals, placed)
			if !holds {
				continue // It shows no terminal.
			}
			window.Active = shown.ID == found.View.Active
			session.Windows = append(session.Windows, window)
		}
		for _, block := range found.Blocks {
			id, terminal := terminals[block.ID]
			switch {
			case !terminal || placed[block.ID]:
			case block.Placement == "placed":
				return reply, fail(driverprotocol.ErrorFailed, "Rex changed while it was read")
			default:
				session.Detached = append(session.Detached, id)
			}
		}
		reply.Sessions = append(reply.Sessions, session)
	}
	return reply, nil
}

func (w viewWindow) window(terminals map[string]string, placed map[string]bool) (window driverprotocol.LayoutWindow, holds bool) {
	window = driverprotocol.LayoutWindow{ID: plainID(w.ID), Name: displayName(w.Label), Floating: []string{}}
	var cell func(node *viewNode) *driverprotocol.LayoutCell
	cell = func(node *viewNode) *driverprotocol.LayoutCell {
		if node == nil {
			return nil
		}
		if node.Split == nil {
			id, terminal := terminals[node.Block]
			if !terminal {
				return nil
			}
			placed[node.Block] = true
			return &driverprotocol.LayoutCell{Pane: id}
		}
		first, second := cell(&node.Split.Before), cell(&node.Split.After)
		if first == nil {
			return second
		}
		if second == nil {
			return first
		}
		split := driverprotocol.LayoutColumns
		if node.Split.Direction == "vertical" {
			split = driverprotocol.LayoutRows
		}
		return &driverprotocol.LayoutCell{Split: split, Ratio: node.Split.Ratio, First: first, Second: second}
	}
	for _, layer := range w.Layers {
		tree := cell(layer.Layout)
		if tree == nil {
			continue
		}
		if layer.Kind == "tiled" {
			window.Root = tree
		} else {
			window.Floating = append(tree.Panes(), window.Floating...)
		}
	}
	focused, zoomed := terminals[w.Focused], terminals[w.Zoomed]
	if zoomed != "" {
		focused, window.Zoomed = zoomed, true
	}
	if focused != "" {
		window.Focused = &focused
	}
	return window, window.Root != nil || len(window.Floating) != 0
}

// plainID is a Rex ID in the characters that the protocol allows.
func plainID(id string) string {
	_, uuid, _ := strings.Cut(id, ":")
	return uuid
}

// displayName drops what a name may not hold; it is shown, never compared.
func displayName(label string) string {
	const limit = 256
	runes := slices.DeleteFunc([]rune(strings.ToValidUTF8(label, "")), func(r rune) bool { return !plain(string(r), limit) })
	name := string(runes)
	for len(name) > limit {
		runes = runes[:len(runes)-1]
		name = string(runes)
	}
	return name
}
