package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native extension_install_command/skills.rs settle_skills (:131-136) ends an
// Ops install or upgrade with retiredSquadHint after the skill report, and
// post_upgrade.rs record adds restartHint after it.
func TestOpsInstallReportsTheRetiredSquadAfterItsSkills(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv(home.EnvHome, filepath.Join(world, "tmt-home"))
	t.Setenv("TMT_HOME", "")
	prefix := filepath.Join(world, "prefix")
	if got := extensionRetiredSquadHint("ops", prefix); got != "" {
		t.Fatalf("hint without a retired Squad = %q", got)
	}
	if err := os.MkdirAll(filepath.Join(prefix, "lib", "tmt-squad"), 0o700); err != nil {
		t.Fatal(err)
	}
	hint := extensionRetiredSquadHint("ops", prefix)
	if !strings.Contains(hint, "Squad at "+filepath.Join(prefix, "lib", "tmt-squad")+" is left as it is") {
		t.Fatalf("ops hint = %q", hint)
	}
	if got := extensionRetiredSquadHint("colab", prefix); got != "" {
		t.Fatalf("colab hint = %q", got)
	}
	report := localExtensionInstallReport{product: "ops", executable: "/x/bin/tmt-ops", version: "1.2.3",
		skills: []string{}, retiredSquadHint: hint, restartHint: "restart notice"}
	body, err := report.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	skills, squad, restart := strings.Index(text, `"skills"`), strings.Index(text, `"retiredSquadHint"`), strings.Index(text, `"restartHint"`)
	if skills < 0 || !(skills < squad && squad < restart) {
		t.Fatalf("field order = %s", text)
	}
	var human bytes.Buffer
	if err := report.Human(&human); err != nil {
		t.Fatal(err)
	}
	if out := human.String(); !strings.Contains(out, hint+"\nrestart notice\n") {
		t.Fatalf("human = %q", out)
	}
}
