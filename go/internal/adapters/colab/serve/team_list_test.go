package serve

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A team Work page that holds a waiting question still lists its team, so
// the team tree keeps it, and its row counts the question for the reader.
func TestATeamPageWithAQuestionListsItsTeamAndWhatNeedsYou(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	seed := [32]byte{2}
	sign := ed25519.NewKeyFromSeed(seed[:])
	newPage := func(op string, payload object) {
		raw := wire(t, payload)
		now := uint64(time.Now().UnixMilli())
		r := colabmodel.ManagementRequest{Space: f.Space(), Page: colabmodel.SpaceScopePage, OperationID: op, Operation: "page.new", Payload: raw, SenderDevice: id(2), IssuedAt: now, ExpiresAt: now + 60_000}
		input, err := r.Encode()
		must(t, err)
		f.request(t, "POST", BrowserManagementPath, wire(t, object{"request": encode(input), "payload": encode(raw), "signature": encode(ed25519.Sign(sign, input))}), device(t, 2), 200)
	}
	edit := func(target, op string, structured object) {
		_, err := Edit(t.Context(), f.root, f.Server.exe, target, op, func(*page.View) (colabdecoder.ContentEdit, error) {
			return colabdecoder.ContentEdit{Structured: structured}, nil
		})
		must(t, err)
	}
	team := func(name string) object {
		return object{"kind": "workfields", "action": "page.set", "body": object{"team": name}}
	}
	lead, sub := newPageID(f.Space(), id(60)), newPageID(f.Space(), id(70))
	newPage(id(60), object{"pageId": lead, "title": "GUI squad"})
	edit(lead, id(61), team("tmt-gui"))
	newPage(id(70), object{"pageId": sub, "title": "Side panel", "parentPageId": lead})
	edit(sub, id(71), team("gui-4"))
	edit(lead, id(72), object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{
		object{"op": "insert", "id": id(8), "type": "todo", "text": "Review the team tree"},
		object{"op": "insert", "id": id(9), "type": "question", "text": "Should the team capture both themes?", "after": id(8), "props": object{"kind": "short", "state": "waiting", "description": "The lead decides this."}},
	}}})
	listed, err := f.listed(t.Context(), "")
	must(t, err)
	rows := map[string]struct {
		Fields   map[string]any `json:"fields"`
		NeedsYou int            `json:"needsYou"`
		Waiting  bool           `json:"waiting"`
		Parent   *struct {
			Page string `json:"page"`
		} `json:"parent"`
	}{}
	for _, p := range listed.Pages {
		row := rows[p.ID]
		if len(p.Summary) > 0 {
			must(t, json.Unmarshal(p.Summary, &row))
		}
		rows[p.ID] = row
	}
	if l := rows[lead]; l.Fields["team"] != "tmt-gui" || l.NeedsYou != 1 || !l.Waiting || l.Parent != nil {
		t.Fatalf("lead row %+v", l)
	}
	if s := rows[sub]; s.Fields["team"] != "gui-4" || s.Parent == nil || s.Parent.Page != lead {
		t.Fatalf("sub-lead row %+v", s)
	}
}
