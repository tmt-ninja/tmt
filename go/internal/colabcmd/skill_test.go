package colabcmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSkillPrintsTheBundledSkillAndEveryReferenceWithoutState(t *testing.T) {
	skills := "../../../extensions/tmt-colab/skills"
	root := t.TempDir()
	if err := os.CopyFS(filepath.Join(root, skillRoot), os.DirFS(skills)); err != nil {
		t.Fatal(err)
	}
	bundle := os.DirFS(root)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
	run := func(args ...string) string {
		t.Helper()
		var out, errs bytes.Buffer
		if code := Run(args, nil, &out, &errs, bundle); code != 0 {
			t.Fatalf("%v: %d %s", args, code, errs.String())
		}
		return out.String()
	}
	want := func(file string) string {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(skills, file))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if run("skill") != want("tmt-colab/SKILL.md") {
		t.Fatal("skill bytes differ")
	}
	refs, err := os.ReadDir(filepath.Join(skills, "tmt-colab", "references"))
	if err != nil || len(refs) == 0 {
		t.Fatal("no references", err)
	}
	for _, ref := range refs {
		name := ref.Name()[:len(ref.Name())-len(".md")]
		if run("skill", name) != want("tmt-colab/references/"+ref.Name()) {
			t.Fatal("reference differs:", name)
		}
	}
	if run("skill", "tmt-design-system") != want("tmt-design-system/SKILL.md") {
		t.Fatal("companion skill differs")
	}
	for _, bad := range []string{"missing", "../tmt-colab/SKILL", "tmt-colab"} {
		var out, errs bytes.Buffer
		if Run([]string{"skill", bad}, nil, &out, &errs, bundle) == 0 || out.Len() != 0 {
			t.Fatal("accepted", bad)
		}
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Fatal("skill wrote home state", entries)
	}
}
