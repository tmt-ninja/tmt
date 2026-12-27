package colabschema

import (
	"reflect"
	"testing"
)

// A page of before may hold a creator, a creation recipient, both or neither
// beside its owner. The owner counts at reading, and the first owner write
// leaves one answer (#9439). The questions keep the agent each is assigned to.
func TestPageHasOneOwner(t *testing.T) {
	const page, machine = "10000000-0000-4000-8000-000000000001", "10000000-0000-4000-8000-000000000002"
	agent := func(n string) fieldsMap {
		return fieldsMap{"id": "10000000-0000-4000-8000-00000000000" + n, "name": "agent-" + n}
	}
	attribution := fieldsMap{"writerId": page, "timeMs": number(1)}
	creator := fieldsMap{"agent": agent("4"), "attribution": attribution}
	recipient := fieldsMap{"agentId": agent("5")["id"], "machineId": machine}
	// One is assigned to the old recipient, one to another agent, one to nobody.
	questions := func() []any {
		return []any{
			fieldsMap{"id": "20000000-0000-4000-8000-00000000000a", "state": "open", "agent": agent("5"), "attribution": attribution},
			fieldsMap{"id": "20000000-0000-4000-8000-00000000000b", "state": "handled", "agent": agent("7"), "attribution": attribution},
			fieldsMap{"id": "20000000-0000-4000-8000-00000000000c", "state": "open", "attribution": attribution},
		}
	}
	for name, tc := range map[string]struct {
		meta fieldsMap
		want fieldsMap
	}{
		"owner, creator and recipient differ": {fieldsMap{"owner": agent("3"), "creator": creator, "creationRecipient": recipient}, agent("3")},
		"creator and recipient differ":        {fieldsMap{"creator": creator, "creationRecipient": recipient}, agent("4")},
		"recipient alone has the byline":      {fieldsMap{"creationRecipient": recipient, "originalAuthor": "agent-5"}, agent("5")},
		"recipient without a byline":          {fieldsMap{"creationRecipient": recipient}, fieldsMap{"id": agent("5")["id"], "name": agent("5")["id"]}},
		"who made it is no owner":             {fieldsMap{"originalAuthor": "agent-5"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			tc.meta["title"], tc.meta["questions"] = "Page", questions()
			if got := PageOwner(tc.meta); !reflect.DeepEqual(got, tc.want) {
				t.Fatal(got)
			}
			base := fieldsMap{"html": "", "meta": tc.meta}
			for _, next := range []any{agent("6"), nil} {
				edit := fieldsMap{"kind": "workfields", "action": "page.set", "body": fieldsMap{"owner": next}, "attribution": attribution}
				after, err := EditContent(base, "", nil, nil, nil, edit, nil)
				if err != nil {
					t.Fatal(err)
				}
				want := fieldsMap{"title": "Page", "questions": questions()}
				if tc.meta["originalAuthor"] != nil {
					want["originalAuthor"] = tc.meta["originalAuthor"]
				}
				if next != nil {
					want["owner"] = next
				}
				if !reflect.DeepEqual(after["meta"], want) {
					t.Fatal(after["meta"])
				}
			}
			// Another field leaves what the page held.
			edit := fieldsMap{"kind": "workfields", "action": "page.set", "body": fieldsMap{"next": "Read it"}, "attribution": attribution}
			after, err := EditContent(base, "", nil, nil, nil, edit, nil)
			if err != nil || !reflect.DeepEqual(PageOwner(obj(after["meta"])), tc.want) {
				t.Fatal(after, err)
			}
		})
	}
}
