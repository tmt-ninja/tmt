package page

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// AgentContent is the content of a new page for an agent.
func AgentContent(id, name string) Object {
	who := Object{"id": id, "name": name}
	return Object{"meta": Object{"title": name, "pageType": "blocks", "owner": who, "agent": who}, "html": "", "blocks": Object{}}
}

// AgentPageEmpty reports whether the page of an agent that is gone holds only
// what the sync of the agents' pages wrote (#9613), as far as the space itself
// can tell. w is the writer that the sync has here. In doubt it is not empty.
func (o *Owner) AgentPageEmpty(ctx context.Context, v *View, w Writer) (bool, error) {
	a := v.snapshot.Authority
	p := a.Policy
	if v.snapshot.Frozen || !p.Writable() || p.Epoch != 1 || p.Link || p.Public || p.CurrentHistory || p.RetentionSet {
		return false, nil
	}
	for _, kind := range []string{"member", "link", "bridge"} {
		if len(a.PagePrincipals(kind)) > 0 {
			return false, nil
		}
	}
	if !v.onlyAgent() || !v.onlyFrom(w) || !v.undiscussed() {
		return false, nil
	}
	return o.Store.AgentPageUnused(ctx, v.snapshot)
}

// onlyAgent compares the content with that of a new page. After the agent was
// renamed, the page's owner still has the earlier name.
func (v *View) onlyAgent() bool {
	meta := object(v.Content["meta"])
	agent, owner := object(meta["agent"]), object(meta["owner"])
	id, name := str(agent["id"]), str(agent["name"])
	if id == "" || name == "" || str(owner["name"]) == "" {
		return false
	}
	expected := AgentContent(id, name)
	object(expected["meta"])["owner"] = Object{"id": id, "name": owner["name"]}
	was, err := json.Marshal(expected)
	if err != nil {
		return false
	}
	now, err := json.Marshal(v.Content)
	return err == nil && string(was) == string(now)
}

// undiscussed reports whether nobody commented, asked, attached or holds a lock.
// A lock that was released leaves a record, which is no content.
func (v *View) undiscussed() bool {
	for _, roots := range v.Own {
		for root, records := range roots {
			all, ok := records.(Object)
			if !ok || !slices.Contains(colabschema.OwnRoots, root) {
				return false
			}
			for _, record := range all {
				if r := object(record); root != "messages" || r["kind"] != "edit-lock" || r["released"] != true {
					return false
				}
			}
		}
	}
	return true
}

// ArchiveAgentPage archives this exact view of a page that AgentPageEmpty takes
// for empty. The store looks again in the transaction that archives.
func (o *Owner) ArchiveAgentPage(ctx context.Context, v *View, operation string) ([]byte, error) {
	return o.agentTransition(ctx, v, operation, "page.archive", o.Store.ArchiveAgentPage)
}

// RestoreAgentPage brings back a page that ArchiveAgentPage archived.
func (o *Owner) RestoreAgentPage(ctx context.Context, v *View, operation string) ([]byte, error) {
	return o.agentTransition(ctx, v, operation, "page.unarchive", o.Store.RestoreAgentPage)
}

func (o *Owner) agentTransition(ctx context.Context, v *View, operation, action string, commit func(context.Context, *colabstore.Keyring, *colabstore.PageSnapshot, *colabmodel.StatementEnvelope, string) ([]byte, error)) ([]byte, error) {
	a := v.snapshot.Authority
	raw, err := json.Marshal(Object{"pageId": a.Page})
	if err != nil {
		return nil, err
	}
	statement, err := o.Key.SignStatement(&a.Head, action, raw)
	if err != nil {
		return nil, err
	}
	return commit(ctx, o.Key, v.snapshot, statement, operation)
}
