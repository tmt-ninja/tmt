package herdr

import (
	"time"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
)

func validAgentName(name string) bool {
	if len(name) == 0 || len(name) > 32 || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (d *driver) agentRows(socket string, until time.Time) ([]jsonRow, *herdrFailure) {
	result, err := d.call(socket, until, "agent", "list")
	if err != nil {
		return nil, err
	}
	rows := field[[]jsonRow](result, "agents")
	if rows == nil {
		return nil, malformed("Herdr agent list is malformed")
	}
	return rows, nil
}

// readAgent distinguishes a missing agent from a present but unnamed agent.
func readAgent(rows []jsonRow, terminal string) (present bool, name *string, failure *herdrFailure) {
	for _, item := range rows {
		row := item.row
		id := field[*string](row, "terminal_id")
		if id == nil {
			return false, nil, malformed("Herdr listed an agent without a terminal")
		}
		if *id != terminal {
			continue
		}
		if present {
			return false, nil, malformed("Herdr listed two agents in one terminal")
		}
		present = true
		if raw, ok := row["name"]; ok && string(raw) != "null" {
			name = field[*string](row, "name")
			if name == nil || !validAgentName(*name) {
				return false, nil, malformed("Herdr listed an agent name that cannot be read")
			}
		}
	}
	return present, name, nil
}

func (d *driver) fencedPane(body driverprotocol.NameAgentRequest, until time.Time) (*listedPane, *driverprotocol.DriverError) {
	gone := func() *driverprotocol.DriverError {
		return driverprotocol.NewDriverError(driverprotocol.ErrorNotFound, "the pane no longer holds that binding")
	}
	pane, err := d.find(body.Socket, body.PaneID, until)
	if err != nil {
		return nil, err.protocol()
	}
	if pane == nil || !bindingMatches(pane.tokens, body.BindingID) {
		return nil, gone()
	}
	proc, err := d.processInfo(body.Socket, pane.target, until)
	if err != nil {
		return nil, err.protocol()
	}
	if proc == nil || proc.shellPID != body.PanePID {
		return nil, gone()
	}
	return pane, nil
}

func (d *driver) NameAgent(request driverprotocol.Request[driverprotocol.NameAgentRequest]) *driverprotocol.DriverError {
	until := deadline(request.DeadlineMs)
	body := request.Body
	if err := d.validatePane(body.Socket, body.PaneID); err != nil {
		return err
	}
	if !validPID(body.PanePID) {
		return badRequest("the pane pid is invalid")
	}
	switch {
	case body.Name != nil && body.Expected != nil:
		return badRequest("expected goes only with name null")
	case body.Name == nil && (body.Expected == nil || *body.Expected == ""):
		return badRequest("name null needs the expected agent name")
	case body.Name != nil && !validAgentName(*body.Name):
		return driverprotocol.NewDriverError(driverprotocol.ErrorRefused,
			"a Herdr agent name starts with a lowercase letter and holds only lowercase letters, digits, '-' or '_' (1-32 characters)")
	}
	rows, err := d.agentRows(body.Socket, until)
	if err != nil {
		return err.protocol()
	}
	present, current, err := readAgent(rows, body.PaneID)
	if err != nil {
		return err.protocol()
	}
	// The pane fence is the last observation before Herdr's rename.
	pane, failure := d.fencedPane(body, until)
	if failure != nil {
		return failure
	}
	next := "--clear"
	if body.Name != nil {
		if !present {
			return driverprotocol.NewDriverError(driverprotocol.ErrorNoAgent, "Herdr recognizes no agent in the pane")
		}
		if current != nil && *current == *body.Name {
			return nil
		}
		next = *body.Name
	} else if current == nil || *current != *body.Expected {
		return nil
	}
	_, err = d.execute(body.Socket, until, "agent", "rename", pane.target, next)
	if err == nil {
		return nil
	}
	failure = err.protocol()
	switch err.apiCode {
	case "invalid_agent_name", "agent_name_taken":
		failure.Code = driverprotocol.ErrorRefused
	case "agent_not_found":
		failure.Code = driverprotocol.ErrorNoAgent
	case "agent_launch_pending":
		failure.Code = driverprotocol.ErrorNotReady
	}
	return failure
}
