package colabschema

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestInlineMarkdownAndAutolinkFollowTheSharedVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../extensions/tmt-colab/contracts/vectors/blocks-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Markdown []struct {
			Name    string
			Text    string
			Marks   []any
			Written [][2]int
			Expect  any
		}
		Autolink []struct {
			Name  string
			Text  string
			Marks []any
			Links []struct {
				From  int    `json:"from"`
				To    int    `json:"to"`
				Value string `json:"value"`
			}
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&v); err != nil || len(v.Markdown) < 30 || len(v.Autolink) == 0 {
		t.Fatal("vectors", err)
	}
	normal := func(x any) any {
		b, _ := json.Marshal(x)
		var out any
		json.Unmarshal(b, &out)
		return out
	}
	for _, c := range v.Markdown {
		marks := c.Marks
		if marks == nil {
			marks = []any{}
		}
		r := richOf(fieldsMap{"s": c.Text, "marks": marks})
		written := c.Written
		if written == nil {
			written = [][2]int{{0, len(r.chars)}}
		}
		r.markdown(written)
		if got, want := normal(r.value()), normal(c.Expect); !reflect.DeepEqual(got, want) {
			t.Errorf("markdown %s:\n got %v\nwant %v", c.Name, got, want)
		}
	}
	for _, c := range v.Autolink {
		marks := c.Marks
		if marks == nil {
			marks = []any{}
		}
		r := richOf(fieldsMap{"s": c.Text, "marks": marks})
		before := normal(r.value())
		r.autolink([][2]int{{0, len(r.chars)}})
		var got []any
		for _, m := range normal(r.value()).(map[string]any)["marks"].([]any) {
			if m.(map[string]any)["mark"] == "link" && !containsMark(before, m) {
				got = append(got, map[string]any{"from": m.(map[string]any)["from"], "to": m.(map[string]any)["to"], "value": m.(map[string]any)["value"]})
			}
		}
		want, _ := normal(c.Links).([]any)
		if len(got) != len(want) || len(got) > 0 && !reflect.DeepEqual(got, want) {
			t.Errorf("autolink %s:\n got %v\nwant %v", c.Name, got, want)
		}
	}
}

func containsMark(value any, mark any) bool {
	for _, m := range value.(map[string]any)["marks"].([]any) {
		if reflect.DeepEqual(m, mark) {
			return true
		}
	}
	return false
}
