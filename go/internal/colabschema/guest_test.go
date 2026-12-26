package colabschema

import (
	"errors"
	"maps"
	"testing"
)

const (
	shownFile = "50000000-0000-4000-8000-000000000001"
	goneFile  = "50000000-0000-4000-8000-000000000002"
	otherFile = "50000000-0000-4000-8000-000000000003" // on another page
)

func guestImage(token string) map[string]any {
	return map[string]any{"type": "image", "parent": "root", "pos": "m", "props": map[string]any{"images": []any{map[string]any{"src": "colab-attachment:" + token}}}}
}

func TestAGuestAddsNoFile(t *testing.T) {
	before := PageState{Meta: map[string]any{}, Blocks: map[string]any{"a": guestImage(shownFile)}}
	trash := map[string]any{"b": guestImage(goneFile)}
	may := func(id string, block map[string]any) error {
		after := PageState{Meta: before.Meta, Blocks: maps.Clone(before.Blocks)}
		after.Blocks[id] = block
		return GuestMay(before, trash, PageResult{Page: after}, func(id string) bool { return id == "b" }, false)
	}
	files := map[string]any{"type": "image", "parent": "root", "pos": "n", "props": map[string]any{"files": []any{map[string]any{"name": "x", "href": "colab-attachment:" + otherFile}}}}
	for name, block := range map[string]map[string]any{
		"from another page": guestImage(otherFile), "by its short name": guestImage(otherFile[:8]),
		"that the owner took off": guestImage(goneFile), "in a list of files": files,
	} {
		for _, id := range []string{"new", "a"} {
			var refused *BlockRefused
			if err := may(id, block); !errors.As(err, &refused) {
				t.Errorf("a file %s in block %s: %v", name, id, err)
			}
		}
	}
	for id, block := range map[string]map[string]any{"copy": guestImage(shownFile), "b": guestImage(goneFile)} {
		if err := may(id, block); err != nil {
			t.Errorf("%s: %v", id, err)
		}
	}
	for file, want := range map[string]bool{shownFile: true, goneFile: false, otherFile: false, "": false} {
		if GuestFile(before.Blocks, file) != want {
			t.Errorf("file %q: want %v", file, want)
		}
	}
}

// A new block type lands in one of the two lists here, by someone's decision.
func TestEveryBlockTypeSaysWhatAGuestMayDo(t *testing.T) {
	onlyMoves := map[string]bool{"mockup": true, "question": true, "work-bundle": true}
	for kind := range blockTypes {
		if guestEdits[kind] == onlyMoves[kind] {
			t.Errorf("%q: may a guest edit it (guestEdits), or only move it (this test)?", kind)
		}
	}
	for kind := range guestEdits {
		if _, ok := blockTypes[kind]; !ok && kind != "row" {
			t.Errorf("%q is no block type", kind)
		}
	}
	if !guestOnlyMoves(fieldsMap{"type": "new"}) {
		t.Error("a guest edits a block that nobody decided on")
	}
}

func TestAGuestGivesNoWorkToAnyone(t *testing.T) {
	block := func(kind, text string, props map[string]any) map[string]any {
		return map[string]any{"type": kind, "parent": "root", "pos": "m", "props": props, "text": map[string]any{"s": text}}
	}
	topic := map[string]any{"topic": true, "code": "T-1234"}
	owned := map[string]any{"code": "T-5678", "owner": map[string]any{"id": "a", "name": "Helper"}}
	assigned := map[string]any{"assignee": "helper"}
	before := PageState{Meta: map[string]any{}, Blocks: map[string]any{
		"topic block": block("topic", "Plan", owned),
		"heading":     block("heading", "Plan", map[string]any{}), "topic": block("heading", "Plan", topic), "old topic": block("heading", "Plan", map[string]any{"topic": true}),
		"todo": block("todo", "Ship", map[string]any{}), "assigned": block("todo", "Ship", assigned),
	}}
	may := func(id string, block map[string]any) error {
		after := PageState{Meta: before.Meta, Blocks: maps.Clone(before.Blocks)}
		off := map[string]any{}
		if block != nil {
			after.Blocks[id] = block
		} else {
			off[id] = after.Blocks[id]
			delete(after.Blocks, id)
		}
		return GuestMay(before, nil, PageResult{Page: after, Off: off}, func(string) bool { return false }, false)
	}
	for name, c := range map[string]struct {
		id    string
		block map[string]any
	}{
		"sets a topic":                  {"heading", block("heading", "Plan", map[string]any{"topic": true})},
		"sets a code":                   {"heading", block("heading", "Plan", map[string]any{"code": "T-1234"})},
		"changes a topic's code":        {"topic", block("heading", "Plan", map[string]any{"topic": true, "code": "T-9999"})},
		"removes a topic":               {"topic", block("heading", "Plan", map[string]any{})},
		"turns a topic into text":       {"topic", block("paragraph", "Plan", map[string]any{})},
		"deletes a topic":               {"topic", nil},
		"adds a topic":                  {"new", block("heading", "New", topic)},
		"adds a topic block":            {"new", block("topic", "New", map[string]any{})},
		"makes a heading a topic block": {"topic", block("topic", "Plan", map[string]any{"code": "T-1234"})},
		"deletes a topic block":         {"topic block", nil},
		"takes a topic from its owner":  {"topic block", block("topic", "Plan", map[string]any{"code": "T-5678"})},
		"archives a topic":              {"topic block", block("topic", "Plan", map[string]any{"code": "T-5678", "owner": owned["owner"], "archived": map[string]any{"at": 1, "by": "Guest"}})},
		"assigns a to-do":               {"todo", block("todo", "Ship", assigned)},
		"gives a to-do to another":      {"assigned", block("todo", "Ship", map[string]any{"assignee": "other"})},
		"takes a to-do from someone":    {"assigned", block("todo", "Ship", map[string]any{})},
		"deletes an assigned to-do":     {"assigned", nil},
		"adds an assigned to-do":        {"new", block("todo", "New", assigned)},
		"turns an assignment into text": {"assigned", block("paragraph", "Ship", map[string]any{})},
	} {
		var refused *BlockRefused
		if err := may(c.id, c.block); !errors.As(err, &refused) || refused.Code != "COLAB_GUEST" {
			t.Errorf("a guest %s: %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		id    string
		block map[string]any
	}{
		"edits a topic's text":        {"topic", block("heading", "Better plan", topic)},
		"edits a topic block's title": {"topic block", block("topic", "Better plan", owned)},
		"edits a topic from before":   {"old topic", block("heading", "Better plan", topic)},
		"ticks an assigned to-do":     {"assigned", block("todo", "Shipped", map[string]any{"assignee": "helper", "checked": true})},
		"says that it is not a topic": {"heading", block("heading", "Plan", map[string]any{"topic": false})},
		"adds a heading":              {"new", block("heading", "New", map[string]any{})},
		"adds a to-do":                {"new", block("todo", "New", map[string]any{"checked": true})},
		"deletes a heading":           {"heading", nil},
		"deletes a to-do":             {"todo", nil},
	} {
		if err := may(c.id, c.block); err != nil {
			t.Errorf("a guest %s: %v", name, err)
		}
	}
}

func TestAGuestGetsTheMetadataThatThePageShows(t *testing.T) {
	file := func(id string) any { return map[string]any{"attachmentId": id} }
	meta := map[string]any{"title": "T", "pageType": "blocks", "attachments": []any{file(shownFile), file(goneFile)}}
	for _, hidden := range []string{"owner", "work", "questions", "creator", "publisherAgent", "resources", "agent", "pageState", "template"} {
		meta[hidden] = "secret"
	}
	got := asJSON(t, GuestMeta(meta, map[string]any{"a": guestImage(shownFile)}))
	if want := `{"attachments":[{"attachmentId":"` + shownFile + `"}],"pageType":"blocks","title":"T"}`; got != want {
		t.Fatal(got)
	}
}
