package colabcmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSkillPrintsTheBundledSkillAndEveryGuideWithoutState(t *testing.T) {
	skills, guides := "../../../extensions/tmt-colab/skills", "../../../extensions/tmt-colab/guides"
	root := t.TempDir()
	if err := os.CopyFS(filepath.Join(root, skillRoot), os.DirFS(skills)); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(root, guideRoot), os.DirFS(guides)); err != nil {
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
		raw, err := os.ReadFile(filepath.Join(root, file))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	skill := run("skill")
	if !strings.HasPrefix(skill, "---\nname: tmt-page\n") || skill != want("skills/tmt-page/SKILL.md") {
		t.Fatal("skill bytes differ")
	}
	refs, err := os.ReadDir(guides)
	if err != nil || len(refs) == 0 {
		t.Fatal("no references", err)
	}
	for _, ref := range refs {
		name := ref.Name()[:len(ref.Name())-len(".md")]
		if run("skill", name) != want("guides/"+ref.Name()) {
			t.Fatal("reference differs:", name)
		}
	}
	if run("skill", "tmt-design-system") != want("skills/tmt-design-system/SKILL.md") {
		t.Fatal("companion skill differs")
	}
	for _, bad := range []string{"missing", "../tmt-page/SKILL", "tmt-page", "tmt-colab"} {
		var out, errs bytes.Buffer
		if Run([]string{"skill", bad}, nil, &out, &errs, bundle) == 0 || out.Len() != 0 {
			t.Fatal("accepted", bad)
		}
		if text := errs.String(); !strings.Contains(text, " legacy-html, ") || !strings.HasSuffix(strings.TrimSpace(text), ", tmt-design-system.") {
			t.Fatalf("the refusal of %q does not name the parts: %q", bad, text)
		}
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Fatal("skill wrote home state", entries)
	}
}
