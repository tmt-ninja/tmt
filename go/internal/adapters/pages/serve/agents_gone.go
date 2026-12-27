package serve

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// The sync archives the page that it made for an agent once the agent is gone,
// if nobody used the page, and brings it back with the agent (#9613). See
// "Agent pages" in colab-v1.md.

var agentPageKept = codedError{409, "COLAB_AGENT_PAGE_KEPT", colabstore.ErrAgentPageKept}

func ownAgentPage(space, agent string) string {
	return newPageID(space, workID("agent-page", space, agent))
}

// moveAgentPage archives an agent's page or brings it back. The caller holds
// the locks of a write, so what anybody wrote before this counts.
func (s *Server) moveAgentPage(ctx context.Context, m Management, payload []byte, catalog *colabstore.Catalog) (any, error) {
	var agent struct {
		ID string `json:"id"`
	}
	if strict(payload, &agent) != nil || !colabmodel.ValidCoreID(agent.ID) || m.Page != ownAgentPage(m.Space, agent.ID) || m.Actor != "" {
		return nil, colabstore.ErrInvalid
	}
	v, err := s.owner.Read(ctx, m.Page)
	if err != nil {
		return nil, err
	}
	if boundAgent(v).ID != agent.ID || v.Archived() != (m.Operation == "agent.restore") {
		return nil, agentPageKept
	}
	change := s.owner.RestoreAgentPage
	if m.Operation == "agent.archive" {
		// A board begins under this lock, and is open before anyone draws on it.
		s.boards.mu.Lock()
		defer s.boards.mu.Unlock()
		if empty, err := s.agentPageEmpty(ctx, v, catalog); err != nil || !empty {
			return nil, agentPageKept // what cannot be read may be anything
		}
		change = s.owner.ArchiveAgentPage
	} else {
		for _, p := range catalog.Pages {
			if p.Archived || p.Topic {
				continue
			}
			other, err := s.owner.Read(ctx, p.ID)
			if err != nil {
				return nil, err
			}
			if boundAgent(other).ID == agent.ID {
				return nil, agentPageKept // a person gave the agent another page
			}
		}
	}
	data, err := change(ctx, v, m.ID)
	if errors.Is(err, colabstore.ErrAgentPageKept) {
		return nil, agentPageKept
	}
	if err != nil {
		return nil, err
	}
	s.refreshPeers(ctx, "", m.Page)
	return transitionAck(m.ID, data)
}

// agentPageEmpty looks in every place that can hold something of a page. The
// caller holds the lock of the boards.
func (s *Server) agentPageEmpty(ctx context.Context, v *page.View, catalog *colabstore.Catalog) (bool, error) {
	id := ownAgentPage(catalog.Space, boundAgent(v).ID)
	if empty, err := s.owner.AgentPageEmpty(ctx, v, s.local); err != nil || !empty {
		return false, err
	}
	for _, used := range []func(context.Context, string) (bool, error){s.saving, s.inPageStore, s.onBoard, s.shared, s.staged} {
		if is, err := used(ctx, id); err != nil || is {
			return false, err
		}
	}
	// A topic that has a page of its own says there which page it is from.
	for _, p := range catalog.Pages {
		if !p.Topic {
			continue
		}
		topic, err := s.owner.Read(ctx, p.ID)
		if err != nil {
			return false, err
		}
		if of := topicOf(topic); of == nil || str(of["page"]) == id {
			return false, nil
		}
	}
	return true, nil
}

// saving reports whether a tab's change of the page waits for its turn.
func (s *Server) saving(_ context.Context, id string) (bool, error) {
	s.gate.Lock()
	defer s.gate.Unlock()
	for _, save := range s.pending {
		if save.Page == id {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) inPageStore(ctx context.Context, id string) (bool, error) {
	if s.owner.Pages != nil {
		return s.owner.Pages.Local.Used(ctx, id)
	}
	// It is off, and nobody can say what it has.
	return thereOrError(filepath.Join(s.root, "colab", pagestore.DatabaseName))
}

func (s *Server) onBoard(ctx context.Context, id string) (bool, error) {
	if s.boards.failed != nil {
		return true, nil
	}
	if s.boards.set != nil {
		return s.boards.set.Has(ctx, id)
	}
	return thereOrError(filepath.Join(s.root, "colab", pagestore.BoardsName))
}

func thereOrError(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return true, err
}

func (s *Server) shared(_ context.Context, id string) (bool, error) {
	if s.owner.Away.Has(id) || s.sharing.held(id) {
		return true, nil
	}
	list, err := shares.Read(s.root)
	if err != nil {
		return true, err
	}
	_, none := list.Page(id)
	return none == nil || len(list.Earlier(id)) > 0 || len(list.LeftOf(id)) > 0, nil
}

func (s *Server) staged(_ context.Context, id string) (bool, error) {
	return objectchannel.Staged(filepath.Join(s.root, "colab"), id)
}

// goneAgents is what one run found out about the pages of agents that left or
// came back.
type goneAgents struct {
	root, exe, space string
	report           object
}

// move does one step for one page and reports it. It is false without an error
// if the page stays as it is because somebody used it or decided about it,
// which is no news.
func (g goneAgents) move(ctx context.Context, operation, group string, a savedAgent) (bool, error) {
	payload, err := json.Marshal(object{"id": a.ID})
	if err == nil {
		_, _, err = Manage(ctx, g.root, g.exe, Management{Space: g.space, Page: ownAgentPage(g.space, a.ID), ID: colabmodel.NewGeneratedID(), Operation: operation, Payload: encode(payload)})
	}
	if errors.Is(err, colabstore.ErrAgentPageKept) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	g.add(group, a, nil)
	return true, nil
}

func (g goneAgents) fail(a savedAgent, err error) {
	g.add("skipped", a, object{"reason": "failed", "error": object{"code": "COLAB_ERROR", "message": err.Error()}})
}

func (g goneAgents) add(group string, a savedAgent, more object) {
	row := object{"agentId": a.ID, "name": a.Name, "pageId": ownAgentPage(g.space, a.ID)}
	maps.Copy(row, more)
	rows, _ := g.report[group].([]object)
	g.report[group] = append(rows, row)
}
