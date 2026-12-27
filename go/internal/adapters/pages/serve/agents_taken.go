package serve

import (
	"context"
	"errors"
	"log"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

// A page that becomes a squad's page takes in the pages that the sync made for
// the squad's agents, once and without a mark (#9613). See "Agent pages" in
// colab-v1.md.

// agentsAsked bounds all that Core is asked for one squad's page.
const agentsAsked = 15 * time.Second

// ErrAgentPagesLeft reports pages that the squad's page did not take.
var ErrAgentPagesLeft = errors.New("some agent pages were not put under their squad's page")

// TakenAgents has a row for each page that was taken in, and the revision of the
// squad's page after it. Both are empty if there was none.
type TakenAgents struct {
	Pages    []object
	Revision string
}

// GivesTeam returns the team that an edit gives to a page without one.
func GivesTeam(v *page.View, edit object) string {
	body, _ := edit["body"].(object)
	meta, _ := v.Content["meta"].(object)
	if edit["kind"] != "workfields" || str(meta["team"]) != "" {
		return ""
	}
	return str(body["team"])
}

// agentPlaces is where the pages of agents are, at one moment.
type agentPlaces struct {
	space string
	teams map[string]string // the Work page of each team
	loose map[string]bool   // the agents whose own page is under no other
	graph workGraph
}

func readAgentPlaces(ctx context.Context, o *page.Owner) (*agentPlaces, error) {
	c, err := o.Store.Catalog(ctx, o.Key)
	if err != nil {
		return nil, err
	}
	at := &agentPlaces{c.Space, map[string]string{}, map[string]bool{}, workGraph{}}
	own := map[string]string{}
	for _, p := range c.Pages {
		if p.Topic {
			continue
		}
		v, err := o.Read(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		meta, _ := v.Content["meta"].(object)
		if at.graph[p.ID], err = linksOf(meta); err != nil {
			return nil, err
		}
		if p.Archived {
			continue
		}
		noteTeam(at.teams, p.ID, meta)
		if a := boundAgent(v); a.ID != "" && p.ID == ownAgentPage(c.Space, a.ID) {
			own[a.ID] = p.ID
		}
	}
	parents := at.graph.parents()
	for agent, id := range own {
		if _, under := parents[id]; !under {
			at.loose[agent] = true
		}
	}
	return at, nil
}

// noteTeam keeps the first unarchived page of each team.
func noteTeam(teams map[string]string, id string, meta object) {
	if team := str(meta["team"]); team != "" && teams[team] == "" {
		teams[team] = id
	}
}

// TakeAgentPages puts the pages of a squad's agents under the page that an edit
// has just given the team. The caller holds no lock, and calls it once for the
// edit, after its commit. What it returns does not change that edit.
func TakeAgentPages(ctx context.Context, root, exe, core, squad, team string) (TakenAgents, error) {
	var none TakenAgents
	if !agentPagesEnabled(root) {
		return none, nil
	}
	var at *agentPlaces
	err := ReadLocal(ctx, root, exe, func(o *page.Owner) (err error) {
		at, err = readAgentPlaces(ctx, o)
		return err
	})
	if err != nil {
		return none, err
	}
	if at.teams[team] != squad || len(at.loose) == 0 {
		return none, nil
	}
	asked, cancel := context.WithTimeout(ctx, agentsAsked)
	defer cancel()
	agents, _, err := savedAgents(asked, core)
	if err != nil {
		return none, err
	}
	parents, err := agentParents(asked, core, at.teams)
	if err != nil {
		return none, err
	}
	var members []savedAgent
	for _, a := range agents {
		if parents[a.ID] == squad {
			members = append(members, a)
		}
	}
	if len(members) == 0 {
		return none, nil
	}
	// A page that moved before the commit is prepared again from a fresh read.
	for start := time.Now(); ; {
		taken, err := attachAgentPages(ctx, root, exe, squad, team, members)
		if !errors.Is(err, ErrStaleBase) || time.Since(start) > WriteWait || Pause(ctx) != nil {
			return taken, err
		}
	}
}

// attachAgentPages makes one edit of the squad's page. What anybody did since
// the pages were read counts, and each page meets the admission of an attach.
func attachAgentPages(ctx context.Context, root, exe, squad, team string, members []savedAgent) (TakenAgents, error) {
	var taken TakenAgents
	left := false
	out, err := Publish(ctx, root, exe, squad, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		taken, left = TakenAgents{}, false
		at, err := readAgentPlaces(ctx, o)
		if err != nil || at.teams[team] != squad {
			return nil, err
		}
		ids := []any{}
		for _, a := range members {
			if !at.loose[a.ID] {
				continue // a person put it elsewhere, or archived it
			}
			id := ownAgentPage(at.space, a.ID)
			// A lock holds back no person, but nobody asked for this.
			if v.Locked() || at.graph.attachRefusal(squad, id, false) != nil {
				left = true
				continue
			}
			parent := at.graph[squad]
			parent.children = append(slices.Clone(parent.children), id)
			at.graph[squad] = parent
			ids = append(ids, id)
			taken.Pages = append(taken.Pages, object{"agentId": a.ID, "name": a.Name, "pageId": id})
		}
		if len(ids) == 0 {
			return nil, nil
		}
		edit := object{"kind": "work", "action": "subpage.attachAll", "body": object{"pageIds": ids}}
		attribute(edit, w.ID)
		return o.PrepareContent(ctx, v, w, pagemodel.NewGeneratedID(), pagedecoder.ContentEdit{Structured: edit})
	})
	if err != nil {
		return TakenAgents{}, err
	}
	if len(taken.Pages) > 0 {
		taken.Revision = out.Revision
	}
	if left {
		return taken, ErrAgentPagesLeft
	}
	return taken, nil
}

// newSquad is a page that a tab has just given a team.
type newSquad struct{ page, team string }

// takeAgents has squadLoop take in the pages, so the tab does not wait for Core.
func (s *Server) takeAgents(squad newSquad) {
	if s.core == "" {
		return
	}
	select {
	case s.squads <- squad:
	default:
		s.agentPagesLeft(squad.page, errors.New("too many pages got a team at once"))
	}
}

func (s *Server) agentPagesLeft(squad string, err error) {
	log.Printf("colab: the agent pages of page %s were not all put under it; put them there by hand: %v", squad, err)
}

func (s *Server) squadLoop(parent context.Context) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	// The same timer-started worker as watchRelease.
	time.AfterFunc(0, func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case squad := <-s.squads:
				if _, err := TakeAgentPages(ctx, s.root, s.exe, s.core, squad.page, squad.team); err != nil && ctx.Err() == nil {
					s.agentPagesLeft(squad.page, err)
				}
			}
		}
	})
	return func() { cancel(); <-done }
}
