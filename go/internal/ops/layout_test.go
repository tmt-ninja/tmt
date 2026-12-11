package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Ports of layout.rs tests.
func TestOfflineLayoutChecksEveryRepeatAndSourceWithoutData(t *testing.T) {
	wrap := func(body string) string {
		return "<tmt-view version='1'><tmt-repeat each='$.rows' as='row'>" + body + "</tmt-repeat></tmt-view>"
	}
	for _, field := range append(append([]string{}, ownFields...), "task", "model", "custom-field") {
		if err := validateLayout("fields.xml", wrap("<tmt-cell id-bind='row.id' token-bind='row.colors.state' bind='row.fields."+field+"'/>")); err != nil {
			t.Fatal(field, err)
		}
	}
	for _, body := range []string{"<tmt-cell bind='row.fields.Bad'/>", "<tmt-cell from='fields.Bad'/>", "<tmt-cell from='fields.member'/>", "<tmt-cell from='member' format='bad'/>", "<tmt-cell class='w-rem'/>"} {
		err := validateLayout("example.xml", wrap(body))
		if err == nil || err.Code != "LAYOUT_INVALID" || !strings.HasPrefix(err.Message, "example.xml:1:") {
			t.Errorf("%s: %v", body, err)
		}
	}
	if validateLayout("large.xml", strings.Repeat(" ", tui.MaxBytes+1)) == nil {
		t.Fatal("oversize")
	}
}

func TestTheSkillsLayoutExamplesValidateAndMalformedSwitchesDoNot(t *testing.T) {
	skill, err := os.ReadFile("../../../extensions/tmt-ops/skills/tmt-ops/references/markup.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(skill), "## Offline markup authoring")
	blocks := strings.Split(section, "```xml\n")[1:]
	if len(blocks) == 0 {
		t.Fatal("no examples")
	}
	for _, block := range blocks {
		block, _, _ = strings.Cut(block, "```")
		if err := validateLayout("skill.xml", block); err != nil {
			t.Fatal(err)
		}
	}
	wrap := func(body string) string {
		return "<tmt-view version='1'><tmt-repeat each='$.rows' as='row'><tmt-row id-bind='row.id'>" + body + "</tmt-row></tmt-repeat></tmt-view>"
	}
	for _, body := range []string{
		"<tmt-switch><tmt-case min='md'><tmt-cell/></tmt-case></tmt-switch>",
		"<tmt-switch><tmt-case min='100'><tmt-cell/></tmt-case><tmt-default/></tmt-switch>",
		"<tmt-switch><tmt-case min='md'><tmt-cell/></tmt-case><tmt-case min='lg'><tmt-cell/></tmt-case><tmt-default/></tmt-switch>",
		"<tmt-cell hide-below='wide'/>",
		"<tmt-switch><tmt-case min='md'><tmt-cell bind='row.fields.Bad'/></tmt-case><tmt-default/></tmt-switch>",
	} {
		if err := validateLayout("switch.xml", wrap(body)); err == nil || err.Code != "LAYOUT_INVALID" {
			t.Errorf("%s: %v", body, err)
		}
	}
}

func TestLayoutValidateReadsBoundedUTF8Files(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.xml")
	os.WriteFile(good, []byte("<tmt-view version='1'><tmt-repeat each='$.rows' as='row'><tmt-cell id-bind='row.id' bind='row.fields.task'/></tmt-repeat></tmt-view>"), 0o600)
	if document, err := LayoutValidate(good); err != nil || Encode(document) != `{"valid":true,"file":"`+good+`","version":1,"schema":"squad-projected-v1"}` {
		t.Fatal(Encode(document), err)
	}
	missing := filepath.Join(dir, "missing.xml")
	if _, err := LayoutValidate(missing); err == nil || err.Code != "LAYOUT_IO" || err.Message != missing+": No such file or directory (os error 2)" {
		t.Fatal(err)
	}
	bad := filepath.Join(dir, "bad.xml")
	os.WriteFile(bad, []byte("ok\xff"), 0o600)
	if _, err := LayoutValidate(bad); err == nil || err.Message != bad+": invalid utf-8 sequence of 1 bytes from index 2" {
		t.Fatal(err)
	}
	if _, err := LayoutValidate(dir); err == nil || err.Message != dir+": Is a directory (os error 21)" {
		t.Fatal(err)
	}
}
