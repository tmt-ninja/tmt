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

// testdata/toml_edit_settings.json holds toml_edit 0.25.15's own output for
// Config::insert_setting and the view/reset removal, recorded from a probe
// program running the same operations over the same documents.
func TestSettingEditsMatchTomlEdit(t *testing.T) {
	data, err := os.ReadFile("testdata/toml_edit_settings.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Op, Text, Value string
		Path            []string
		Want            struct{ Text, Error *string }
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		doc, err := parseEditDocument(c.Text)
		if err != nil {
			t.Fatalf("%q: %v", c.Text, err)
		}
		if c.Op == "insert" {
			err = doc.insertSetting(c.Path, c.Value)
		} else {
			err = doc.removeSetting(c.Path, true)
		}
		if (err != nil) != (c.Want.Error != nil) {
			t.Errorf("%s %v %q: error %v, want %v", c.Op, c.Path, c.Text, err, c.Want.Error)
			continue
		}
		if err == nil && doc.String() != *c.Want.Text {
			t.Errorf("%s %v %q:\n got %q\nwant %q", c.Op, c.Path, c.Text, doc.String(), *c.Want.Text)
		}
	}
}

// testdata/toml_edit_values.json holds toml_edit 0.25.15's display of new
// string and array values, recorded from the same probe program.
func TestNewValuesMatchTomlEdit(t *testing.T) {
	data, err := os.ReadFile("testdata/toml_edit_values.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Value any
		Want  string
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		var got string
		switch value := c.Value.(type) {
		case string:
			got = tomlString(value)
		case []any:
			items := make([]any, len(value))
			for i, item := range value {
				if number, ok := item.(float64); ok {
					items[i] = int64(number)
				} else {
					items[i] = item
				}
			}
			got = tomlArray(items)
		}
		if got != c.Want {
			t.Errorf("%q: got %q, want %q", c.Value, got, c.Want)
		}
	}
}
