package ops

import (
	"os"
	"strings"
	"testing"
)

const labelMember = "0f6c1a52-6a1c-4a0e-9d5e-1b8f4c2d3e4f"

func TestLabelEditsKeepTheAuthoredArrayAndClearDeletedAssignments(t *testing.T) {
	text := "[workspace.labels]\ndefinitions = [\n  # mine\n  { id = \"pr\", glyph = \"P\", color = \"waiting\", name = \"PR\" },\n" +
		"  { id = \"fix\", glyph = \"F\",   color = \"blocked\", name = \"fix\" }, # keep\n]\n\n[workspace.labels.members]\n" + labelMember + " = \"fix\"\n"
	config, err := configAt(t, text)
	if err != nil {
		t.Fatal(err)
	}
	step := func(edit labelEdit, want string) {
		t.Helper()
		expected, err := config.WorkspaceLabels()
		if err == nil {
			err = config.SaveLabelEdit(expected, edit)
		}
		raw, _ := os.ReadFile(config.path)
		if err != nil || string(raw) != want {
			t.Fatalf("%v: ops.toml =\n%s\nwant\n%s", err, raw, want)
		}
	}
	text = strings.Replace(text, `color = "blocked"`, `color = "working"`, 1)
	step(labelEdit{kind: labelUpsert, label: BoardLabel{"fix", "F", "working", "fix"}}, text)
	// An unchanged label writes nothing.
	step(labelEdit{kind: labelUpsert, label: BoardLabel{"fix", "F", "working", "fix"}}, text)
	moved := "[workspace.labels]\ndefinitions = [\n  { id = \"fix\", glyph = \"F\",   color = \"working\", name = \"fix\" },\n  # mine\n" +
		"  { id = \"pr\", glyph = \"P\", color = \"waiting\", name = \"PR\" }, # keep\n]\n\n[workspace.labels.members]\n" + labelMember + " = \"fix\"\n"
	step(labelEdit{kind: labelMove, id: "fix", index: 0}, moved)
	step(labelEdit{kind: labelDelete, id: "fix"}, "[workspace.labels]\ndefinitions = [\n  # mine\n"+
		"  { id = \"pr\", glyph = \"P\", color = \"waiting\", name = \"PR\" }, # keep\n]\n\n[workspace.labels.members]\n")
	expected, _ := config.WorkspaceLabels()
	if err := config.SaveLabelEdit(expected, labelEdit{kind: labelDelete, id: "fix"}); err == nil || err.Message != "Label no longer exists." {
		t.Fatalf("deleting again: %v", err)
	}
	stale := expected
	stale.Definitions = append([]BoardLabel{{"x", "X", "muted", "x"}}, stale.Definitions...)
	if err := config.SaveLabelEdit(stale, labelEdit{kind: labelUpsert, label: BoardLabel{"pr", "Q", "waiting", "PR"}}); err == nil || err.Message != "Labels changed; reload before saving." {
		t.Fatalf("a stale editor: %v", err)
	}
}

func TestANewLabelWritesTheDefaultsItWasEditedOver(t *testing.T) {
	config, err := configAt(t, "")
	if err != nil {
		t.Fatal(err)
	}
	expected, _ := config.WorkspaceLabels()
	if err := config.SaveLabelEdit(expected, labelEdit{kind: labelUpsert, label: BoardLabel{"label-1", "?", "muted", "x"}}); err != nil {
		t.Fatal(err)
	}
	labels, _ := config.WorkspaceLabels()
	raw, _ := os.ReadFile(config.path)
	if len(labels.Definitions) != 7 || labels.Definitions[6].Name != "x" ||
		!strings.Contains(string(raw), `definitions = [{ id = "working", glyph = "●", color = "working", name = "In progress" }, { id = "review", `) ||
		!strings.HasSuffix(string(raw), `{ id = "label-1", glyph = "?", color = "muted", name = "x" }]`+"\n") {
		t.Fatalf("labels %+v ops.toml =\n%s", labels, raw)
	}
	if err := config.SaveMemberLabel(labels, labelMember, ptr("label-1")); err != nil {
		t.Fatal(err)
	}
	if labels, _ := config.WorkspaceLabels(); labels.Members[labelMember] != "label-1" {
		t.Fatalf("assignment %+v", labels.Members)
	}
}

func TestStatusLabelsRetainExistingAssignments(t *testing.T) {
	for _, id := range []string{"pr", "watch"} {
		c, err := configAt(t, "[workspace.labels.members]\n"+labelMember+" = '"+id+"'\n")
		if err != nil {
			t.Fatal(err)
		}
		labels, err := c.WorkspaceLabels()
		if err != nil || labels.Members[labelMember] != id {
			t.Fatal("lost old label", id, err)
		}
		if err := c.SaveMemberLabel(labels, sceneMember, ptr("done")); err != nil {
			t.Fatal(err)
		}
		raw, _ := os.ReadFile(c.path)
		saved, err := c.WorkspaceLabels()
		if err != nil || saved.Members[labelMember] != id || saved.Members[sceneMember] != "done" || !strings.Contains(string(raw), "definitions = [") {
			t.Fatalf("status round trip %v: %s", err, raw)
		}
	}
}
