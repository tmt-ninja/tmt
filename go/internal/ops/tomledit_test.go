package ops

import (
	"encoding/json"
	"os"
	"testing"
)

// testdata/toml_edit_native.json holds toml_edit 0.25.15's own output for
// the edits Ops makes (clear_me, rename_squad, squad_config_text), recorded
// from a probe program over the same documents.
func TestEditDocumentMatchesTomlEdit(t *testing.T) {
	data, err := os.ReadFile("testdata/toml_edit_native.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Op, Text, Old, New string
		Want               struct {
			Text  *string
			Scope *string
		}
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		doc, err := parseEditDocument(c.Text)
		if err != nil {
			t.Errorf("%s %q: %v", c.Op, c.Text, err)
			continue
		}
		var got *string
		switch c.Op {
		case "clear_me":
			doc.root.remove("me")
			doc.root.remove("me_id")
			got = ptr(doc.String())
		case "rename":
			squads := doc.root.get("squad").table
			entry, _ := squads.remove(c.Old)
			squads.insert(&editKey{name: c.New}, entry.item)
			got = ptr(doc.String())
		case "scope":
			if squad := doc.root.get("squad"); squad != nil && squad.table != nil {
				if item := squad.table.get(c.Old); item != nil {
					text, _ := itemText(item)
					got = &text
				}
			}
		}
		want := c.Want.Text
		if c.Op == "scope" {
			want = c.Want.Scope
		}
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			show := func(s *string) string {
				if s == nil {
					return "<none>"
				}
				return *s
			}
			t.Errorf("%s %q:\n got %q\nwant %q", c.Op, c.Text, show(got), show(want))
		}
	}
}
