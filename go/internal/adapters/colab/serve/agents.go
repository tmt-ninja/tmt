package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

type savedAgent struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (a savedAgent) valid() bool {
	return colabmodel.ValidCoreID(a.ID) && a.Name != "" && len(a.Name) <= 128 && !strings.ContainsFunc(a.Name, unicode.IsControl)
}
func (a savedAgent) identity() object { return object{"id": a.ID, "name": a.Name} }
func boundAgent(v *page.View) savedAgent {
	m, _ := v.Content["meta"].(object)
	a, _ := m["agent"].(object)
	return savedAgent{str(a["id"]), str(a["name"])}
}

var errIdentities = errors.New("COLAB_IDENTITIES_UNAVAILABLE")

// Read both Core answers before making any change. Missing observations
// must never be interpreted as an empty roster or a person who is an agent.
// listed has every row of the answer: an agent is gone only if none is about it.
// A list with an ID twice, in rows of any kind, contradicts itself.
func savedAgents(ctx context.Context, core string) (agents []savedAgent, listed map[string]string, err error) {
	var list struct {
		Identities []struct {
			ID, Name, Lifetime string
			Retired            bool
		}
	}
	if err := readIdentities(ctx, core, &list); err != nil || list.Identities == nil {
		return nil, nil, errIdentities
	}
	var person struct{ Person *struct{ IdentityID string } }
	if ok, _ := callCore(ctx, core, "user.person", object{}, &person, 1<<20); !ok || person.Person != nil && !colabmodel.ValidCoreID(person.Person.IdentityID) {
		return nil, nil, errIdentities
	}
	listed = map[string]string{}
	for _, row := range list.Identities {
		if _, twice := listed[row.ID]; twice || !colabmodel.ValidCoreID(row.ID) || row.Lifetime == "" {
			return nil, nil, errIdentities
		}
		listed[row.ID] = row.Name
		if row.Lifetime != "saved" || row.Retired || person.Person != nil && person.Person.IdentityID == row.ID {
			continue
		}
		a := savedAgent{row.ID, row.Name}
		if !a.valid() {
			return nil, nil, errIdentities
		}
		agents = append(agents, a)
	}
	return agents, listed, nil
}

type agentPage struct{ id, name, title, revision string }

// holdPage notes the first unarchived page that is bound to an agent.
func holdPage(held map[string]agentPage, id string, v *page.View) {
	m, _ := v.Content["meta"].(object)
	if a := boundAgent(v); a.ID != "" && held[a.ID].id == "" {
		held[a.ID] = agentPage{id, a.Name, str(m["title"]), v.Revision}
	}
}

func agentParents(ctx context.Context, core string, teams map[string]string) (map[string]string, error) {
	parents := map[string]string{}
	for team, id := range teams {
		var reply struct{ Members []struct{ ID string } }
		ok, code := callCore(ctx, core, "rooms.roster", object{"room": "squad-" + team}, &reply, 1<<20)
		if code == "ROOM_NOT_FOUND" || code == "ROOM_AMBIGUOUS" {
			continue
		}
		if !ok || reply.Members == nil {
			return nil, errIdentities
		}
		for _, m := range reply.Members {
			if !colabmodel.ValidCoreID(m.ID) {
				return nil, errIdentities
			}
			// Several matching squads leave placement to the person.
			if _, seen := parents[m.ID]; seen {
				parents[m.ID] = ""
			} else {
				parents[m.ID] = id
			}
		}
	}
	return parents, nil
}

// SyncAgents uses the same signed local writes and live owner IPC as the CLI.
// A cleared, archived or deleted deterministic page is never recreated. Pages
// that it archives or brings back have a row only when there are any.
func SyncAgents(ctx context.Context, root, exe, core string) (object, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	agents, listed, err := savedAgents(ctx, core)
	if err != nil {
		return nil, err
	}
	report := object{"created": []object{}, "renamed": []object{}, "skipped": []object{}}
	if len(agents) == 0 {
		return report, nil
	}
	var space string
	held := map[string]agentPage{}
	existing := map[string]string{}
	teams := map[string]string{}
	var gone, back []savedAgent
	err = ReadLocal(ctx, root, exe, func(o *page.Owner) error {
		c, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		space = c.Space
		var w page.Writer
		w.ID, w.Seed, _ = o.Store.LocalWriter(ctx, o.Key) // without it no page counts as empty
		for _, p := range c.Pages {
			if p.Topic {
				continue
			}
			if p.Archived {
				existing[p.ID] = "archived"
				continue
			}
			existing[p.ID] = "unbound"
			v, err := o.Read(ctx, p.ID)
			if err != nil {
				return err
			}
			holdPage(held, p.ID, v)
			if a := boundAgent(v); a.ID != "" && p.ID == ownAgentPage(space, a.ID) {
				if _, here := listed[a.ID]; !here {
					// In doubt it stays, and the owner looks at it again.
					if empty, err := o.AgentPageEmpty(ctx, v, w); err == nil && empty {
						gone = append(gone, a)
					}
				}
			}
			m, _ := v.Content["meta"].(object)
			if team := str(m["team"]); team != "" && teams[team] == "" {
				teams[team] = p.ID
			}
		}
		for _, agent := range slices.Sorted(maps.Keys(listed)) {
			if id := ownAgentPage(space, agent); existing[id] == "archived" && held[agent].id == "" {
				// Without an answer the page stays archived.
				if ours, err := o.Store.AgentArchived(ctx, id); err == nil && ours {
					back = append(back, savedAgent{agent, listed[agent]})
				}
			}
		}
		for _, a := range agents {
			id := ownAgentPage(space, a.ID)
			if existing[id] != "" {
				continue
			}
			named, err := o.Store.NamedPages(ctx, o.Key, id)
			if err != nil {
				return err
			}
			if len(named.Pages) > 0 {
				existing[id] = "deleted"
			}
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) && space == "" {
		return report, nil
	}
	if err != nil {
		return nil, err
	}
	pages := goneAgents{root, exe, space, report}
	failed := map[string]bool{}
	for _, a := range back {
		if ctx.Err() != nil {
			return report, nil // the next run goes on
		}
		moved, err := pages.move(ctx, "agent.restore", "restored", a)
		if moved {
			// From here on it is a page like any other of an agent in the list.
			id := ownAgentPage(space, a.ID)
			err = ReadLocal(ctx, root, exe, func(o *page.Owner) error {
				v, err := o.Read(ctx, id)
				if err != nil || v.Archived() {
					return err
				}
				existing[id] = "unbound"
				holdPage(held, id, v)
				return nil
			})
		}
		if err != nil {
			failed[a.ID] = true
			pages.fail(a, err)
		}
	}
	var parents map[string]string
	var rosterErr error
	for _, a := range agents {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if failed[a.ID] {
			continue
		}
		op := workID("agent-page", space, a.ID)
		id := newPageID(space, op)
		row := object{"agentId": a.ID, "name": a.Name}
		group := "skipped"
		var changeErr error
		if p, found := held[a.ID]; found {
			if p.name == a.Name {
				continue
			}
			id = p.id
			row["previous"], row["retitled"] = p.name, p.title == p.name
			changeErr = renameAgent(ctx, root, exe, p, a)
			if changeErr == nil {
				group = "renamed"
			}
		} else if reason := existing[id]; reason != "" {
			row["reason"] = reason
		} else {
			if parents == nil && rosterErr == nil {
				parents, rosterErr = agentParents(ctx, core, teams)
			}
			if rosterErr != nil {
				row["reason"] = "unavailable"
			} else {
				var attached string
				attached, changeErr = createAgentPage(ctx, root, exe, space, a, parents[a.ID], teams)
				if changeErr == nil {
					group = "created"
					row["parentPageId"] = nil
					if attached != "" {
						row["parentPageId"] = attached
					}
				}
			}
		}
		if changeErr != nil {
			row["reason"] = "failed"
			row["error"] = object{"code": "COLAB_ERROR", "message": changeErr.Error()}
		}
		row["pageId"] = id
		report[group] = append(report[group].([]object), row)
	}
	for _, a := range gone {
		if ctx.Err() != nil {
			break // the next run goes on
		}
		if _, err := pages.move(ctx, "agent.archive", "archived", a); err != nil {
			pages.fail(a, err)
		}
	}
	return report, nil
}

// A page creation is durable even if the independent parent edit loses
// its revision. Report a parent only after that edge has committed.
func createAgentPage(ctx context.Context, root, exe, space string, a savedAgent, parent string, teams map[string]string) (string, error) {
	op := workID("agent-page", space, a.ID)
	id := newPageID(space, op)
	payload, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	_, _, err = Manage(ctx, root, exe, Management{Space: space, Page: id, ID: op, Operation: "agent.create", Payload: encode(payload)})
	if err != nil || parent == "" {
		return "", err
	}
	_, err = Edit(ctx, root, exe, parent, colabmodel.NewGeneratedID(), func(v *page.View) (colabdecoder.ContentEdit, error) {
		m, _ := v.Content["meta"].(object)
		if teams[str(m["team"])] != parent {
			return colabdecoder.ContentEdit{}, ErrStaleBase
		}
		return colabdecoder.ContentEdit{Structured: object{"kind": "work", "action": "subpage.attach", "body": object{"pageId": id}}}, nil
	})
	if err != nil {
		return "", nil
	}
	return parent, nil
}

func renameAgent(ctx context.Context, root, exe string, p agentPage, a savedAgent) error {
	edit := func(kind, action string, body object) error {
		out, err := Edit(ctx, root, exe, p.id, colabmodel.NewGeneratedID(), func(v *page.View) (colabdecoder.ContentEdit, error) {
			if v.Revision != p.revision || boundAgent(v).ID != a.ID {
				return colabdecoder.ContentEdit{}, ErrStaleBase
			}
			return colabdecoder.ContentEdit{Structured: object{"kind": kind, "action": action, "body": body}}, nil
		})
		if err == nil {
			p.revision = out.Revision
		}
		return err
	}
	if p.title == p.name {
		if err := edit("title", "page.title", object{"title": a.Name}); err != nil {
			return err
		}
	}
	return edit("workfields", "page.set", object{"agent": a.identity()})
}

func agentPagesEnabled(root string) bool {
	doc, err := extstate.New(root, filepath.Join(root, "colab", "settings.json"), 4096, "tmt page agents sync")
	if err != nil {
		return false
	}
	raw, err := doc.Read()
	var settings struct{ AgentPages *bool }
	return err == nil && (len(raw) == 0 || json.Unmarshal(raw, &settings) == nil && (settings.AgentPages == nil || *settings.AgentPages))
}

// An observation only marks an existing space. The serve reads the roster
// itself after a burst of identity or room changes settles.
func agentMarker(root string) (*extstate.Document, error) {
	layout, err := extstate.ExistingLayout(root, "colab", []string{"agents-changed"})
	if err != nil || layout == nil {
		return nil, err
	}
	return extstate.New(root, filepath.Join(layout.Directory, "agents-changed"), 64, "tmt page agents sync")
}

// MarkAgents records a lifecycle observation without reading Core identities.
func MarkAgents(ctx context.Context, root string) error {
	doc, err := agentMarker(root)
	if err != nil || doc == nil {
		return err
	}
	return doc.Update(ctx, func([]byte) ([]byte, error) { return []byte(colabmodel.NewGeneratedID()), nil })
}
func markerValue(root string) string {
	doc, err := agentMarker(root)
	if err != nil || doc == nil {
		return ""
	}
	raw, err := doc.Read()
	if err != nil {
		return ""
	}
	return string(raw)
}

func (s *Server) watchAgents(parent context.Context) func() {
	if s.core == "" {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	time.AfterFunc(0, func() {
		defer close(done)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		seen := markerValue(s.root)
		due := time.Now()
		for ctx.Err() == nil {
			now := time.Now()
			if current := markerValue(s.root); current != seen {
				seen = current
				if sooner := now.Add(10 * time.Second); sooner.Before(due) {
					due = sooner
				}
			}
			if !now.Before(due) {
				due = now.Add(10 * time.Minute)
				if agentPagesEnabled(s.root) {
					report, err := SyncAgents(ctx, s.root, s.exe, s.core)
					if ctx.Err() == nil && (err != nil || syncFailed(report)) {
						fmt.Fprintln(os.Stderr, "Some agent pages could not be synced. Run tmt page agents sync to retry.")
					}
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-s.closed:
				return
			case <-ticker.C:
			}
		}
	})
	return func() { cancel(); <-done }
}
func syncFailed(report object) bool {
	for _, item := range report["skipped"].([]object) {
		if item["reason"] == "failed" || item["reason"] == "unavailable" {
			return true
		}
	}
	return false
}

func readIdentities(ctx context.Context, core string, list any) error {
	out, failure := invoke.Run(invoke.Request{Program: core, Args: []string{"ls", "--json"}, Deadline: time.Now().Add(5 * time.Second), MaxStreamBytes: 4 << 20}, func() bool { return ctx.Err() != nil })
	if failure != nil || !out.Status.Success() || json.Unmarshal(out.Stdout, list) != nil {
		return errIdentities
	}
	return nil
}

// LockPresence validates the whole public roster before absence can count
// as retirement. A foreign writer may have identities unknown to this Core.
func LockPresence(ctx context.Context, core string) (map[string]string, error) {
	var list struct {
		Identities []struct {
			ID, Presence string
			Session      struct{ Activity struct{ State string } }
		}
	}
	if err := readIdentities(ctx, core, &list); err != nil || list.Identities == nil {
		return nil, errIdentities
	}
	states := map[string]string{}
	for _, row := range list.Identities {
		if !colabmodel.ValidCoreID(row.ID) || states[row.ID] != "" {
			return nil, errIdentities
		}
		switch row.Presence {
		case "active":
			if row.Session.Activity.State == "ended" {
				row.Presence = "ended"
			}
		case "offline", "unknown":
		default:
			return nil, errIdentities
		}
		states[row.ID] = row.Presence
	}
	return states, nil
}
