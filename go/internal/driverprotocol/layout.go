package driverprotocol

import (
	"encoding/json"
	"errors"
)

const (
	// LayoutColumns puts the first part left of the second one.
	LayoutColumns = "columns"
	// LayoutRows puts the first part above the second one.
	LayoutRows = "rows"
	// layoutDepthMax is the most splits between a window and one of its panes.
	layoutDepthMax = 64
	layoutIDMax    = 64
)

// LayoutRequest asks how the panes of one server are arranged.
type LayoutRequest struct {
	Socket string `json:"socket"`
}

func (r *LayoutRequest) UnmarshalJSON(data []byte) error {
	if err := requireFields(data, nil, []string{"socket"}); err != nil {
		return err
	}
	type alias LayoutRequest
	return json.Unmarshal(data, (*alias)(r))
}

// LayoutResponse answers layout with everything the server holds.
type LayoutResponse struct {
	// ServerID is the promise that this ID and the pane IDs outlive a restart
	// of the server, and that no pane ID is ever given to another pane.
	ServerID *string         `json:"serverId"`
	Sessions []LayoutSession `json:"sessions"`
}

func (r *LayoutResponse) UnmarshalJSON(data []byte) error {
	if err := requireFields(data, []string{"serverId"}, []string{"sessions"}); err != nil {
		return err
	}
	type alias LayoutResponse
	return json.Unmarshal(data, (*alias)(r))
}

// LayoutSession is one session, with its windows in the order a person sees.
type LayoutSession struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Windows []LayoutWindow `json:"windows"`
	// Detached are panes that run in no window.
	Detached []string `json:"detached,omitempty"`
}

func (s *LayoutSession) UnmarshalJSON(data []byte) error {
	if err := requireFields(data, nil, []string{"id", "name", "windows"}); err != nil {
		return err
	}
	type alias LayoutSession
	return json.Unmarshal(data, (*alias)(s))
}

// LayoutWindow is one window. Zoomed says that the focused pane fills it.
type LayoutWindow struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Active   bool        `json:"active"`
	Focused  *string     `json:"focused"`
	Zoomed   bool        `json:"zoomed"`
	Root     *LayoutCell `json:"root"`
	Floating []string    `json:"floating"`
}

func (w *LayoutWindow) UnmarshalJSON(data []byte) error {
	if err := requireFields(data, []string{"focused", "root"}, []string{"id", "name", "active", "zoomed", "floating"}); err != nil {
		return err
	}
	type alias LayoutWindow
	return json.Unmarshal(data, (*alias)(w))
}

// LayoutCell is one pane, or a split into exactly two cells.
type LayoutCell struct {
	Pane   string      `json:"pane,omitempty"`
	Split  string      `json:"split,omitempty"`
	Ratio  float64     `json:"ratio,omitempty"`
	First  *LayoutCell `json:"first,omitempty"`
	Second *LayoutCell `json:"second,omitempty"`
}

func (LayoutResponse) Op() Op { return OpLayout }

// Check refuses an answer that puts anything in two places: a save made from
// it could not say where a member belongs.
func (r LayoutResponse) Check(grammar *Grammar) error {
	if r.ServerID != nil && !layoutID(*r.ServerID) {
		return errors.New("the server ID must be 1-64 of 0-9, a-z, _ and -")
	}
	panes, windows, sessions := make(map[string]bool), make(map[string]bool), make(map[string]bool)
	once := func(seen map[string]bool, id string, valid bool, what string) error {
		if err := require(valid, "a "+what+" ID is outside the declared syntax"); err != nil {
			return err
		}
		if err := require(!seen[id], "a "+what+" is listed twice"); err != nil {
			return err
		}
		seen[id] = true
		return require(len(seen) <= panesMax, "more than 4096 of a "+what)
	}
	pane := func(id string) error { return once(panes, id, grammar.IsPaneID(id), "pane") }
	var walk func(cell *LayoutCell, depth int) error
	walk = func(cell *LayoutCell, depth int) error {
		if cell.Split == "" {
			if err := require(cell.First == nil && cell.Second == nil, "a layout cell is a pane or a split"); err != nil {
				return err
			}
			return pane(cell.Pane)
		}
		if err := require(cell.Pane == "" && (cell.Split == LayoutColumns || cell.Split == LayoutRows) &&
			cell.Ratio > 0 && cell.Ratio < 1 && cell.First != nil && cell.Second != nil, "a layout split is malformed"); err != nil {
			return err
		}
		if err := require(depth < layoutDepthMax, "a layout has more than 64 levels"); err != nil {
			return err
		}
		if err := walk(cell.First, depth+1); err != nil {
			return err
		}
		return walk(cell.Second, depth+1)
	}
	for _, session := range r.Sessions {
		if err := once(sessions, session.ID, layoutID(session.ID), "session"); err != nil {
			return err
		}
		if err := require(plain(session.Name, nameMax), "a session name must be text"); err != nil {
			return err
		}
		active := 0
		for _, window := range session.Windows {
			if err := once(windows, window.ID, layoutID(window.ID), "window"); err != nil {
				return err
			}
			if err := require(plain(window.Name, nameMax), "a window name must be text"); err != nil {
				return err
			}
			if window.Active {
				active++
			}
			var own []string
			if window.Root != nil {
				if err := walk(window.Root, 0); err != nil {
					return err
				}
				own = window.Root.Panes()
			}
			for _, id := range window.Floating {
				if err := pane(id); err != nil {
					return err
				}
				own = append(own, id)
			}
			if err := require(len(own) != 0, "a window holds no pane"); err != nil {
				return err
			}
			held := window.Focused == nil && !window.Zoomed
			for _, id := range own {
				held = held || window.Focused != nil && *window.Focused == id
			}
			if err := require(held, "the focused pane is not in its window"); err != nil {
				return err
			}
		}
		if err := require(active <= 1, "a session has two active windows"); err != nil {
			return err
		}
		for _, id := range session.Detached {
			if err := pane(id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Panes lists the panes of a checked cell, first parts first.
func (c *LayoutCell) Panes() []string {
	if c.Split == "" {
		return []string{c.Pane}
	}
	return append(c.First.Panes(), c.Second.Panes()...)
}

func layoutID(id string) bool {
	if len(id) == 0 || len(id) > layoutIDMax {
		return false
	}
	for _, c := range []byte(id) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'z') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}
