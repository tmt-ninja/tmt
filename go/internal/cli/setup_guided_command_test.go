package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestGuidedSetupReadOnlyDecisions(t *testing.T) {
	world := t.TempDir()
	plain := upgradeTerminal{}
	screen := upgradeTerminal{interaction: clistyle.Interaction{Stdin: true, Stdout: true, Stderr: true}}
	prompt := upgradeTerminal{interaction: clistyle.Interaction{Stdin: true, Stderr: true}}
	pending := guidedSetupCommand{userHome: world, prefix: filepath.Join(world, ".local"),
		extensions: guidedExtensionPlan{{product: "ops", selected: true}}}
	current := guidedSetupCommand{userHome: pending.userHome, prefix: pending.prefix}
	adopt := current
	adopt.agents.Files = []install.SetupPlan{{}}
	before := snapshotInstallFixture(t, world)
	for _, tc := range []struct {
		name   string
		cmd    guidedSetupCommand
		inv    invocation
		screen upgradeTerminal
		want   guidedSetupDecision
		stdout string
		stderr string
	}{
		{"human-refusal", pending, invocation{}, plain, guidedSetupDecision{status: 1},
			"[x] ops     install with bundled skills", "error: " + strings.TrimSuffix(guidedSetupConsentRefusal, ".") + "\n"},
		{"json-refusal", pending, invocation{json: true}, plain, guidedSetupDecision{status: 1},
			`{"error":{"code":"SETUP_CONSENT_REQUIRED","message":"` + guidedSetupConsentRefusal + `"}}` + "\n", ""},
		{"human-current", current, invocation{}, plain, guidedSetupDecision{},
			"✓ Everything is set up\nNext:\n", ""},
		{"json-current", current, invocation{json: true}, plain, guidedSetupDecision{},
			`"applied":false,"skipped":[],"extensions":[]`, ""},
		{"current-needs-adoption", adopt, invocation{json: true}, plain, guidedSetupDecision{next: guidedSetupAdopt}, "", ""},
		{"interactive-selection", pending, invocation{}, screen, guidedSetupDecision{next: guidedSetupSelect},
			"Official extensions (bundled agent skills included)\n", ""},
		{"interactive-consent", pending, invocation{}, prompt, guidedSetupDecision{next: guidedSetupAsk},
			"[x] ops", ""},
		{"yes-needs-apply", pending, invocation{json: true, options: map[string]string{"yes": ""}}, plain,
			guidedSetupDecision{next: guidedSetupApply}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			got := tc.cmd.begin(t.Context(), tc.inv, tc.screen, &stdout, &stderr)
			if got != tc.want {
				t.Fatalf("decision=%+v want=%+v; stdout=%q stderr=%q", got, tc.want, &stdout, &stderr)
			}
			for _, stream := range []struct{ got, want string }{{stdout.String(), tc.stdout}, {stderr.String(), tc.stderr}} {
				if stream.want == "" && stream.got != "" || stream.want != "" && !strings.Contains(stream.got, stream.want) {
					t.Fatalf("stream=%q, want %q", stream.got, stream.want)
				}
			}
			if tc.inv.json && (strings.Contains(stdout.String(), "AGENTS") || strings.Contains(stdout.String(), "Official extensions")) {
				t.Fatalf("JSON included human preview: %q", &stdout)
			}
		})
	}
	if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("read-only guided decisions changed the private fixture")
	}
}

func TestGuidedSetupReadOnlyRefusesInvalidRecord(t *testing.T) {
	world := t.TempDir()
	bin := filepath.Join(world, "bin")
	root := home.Root{Dir: filepath.Join(world, "core")}
	for _, dir := range []string{bin, root.Dir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	if err := os.WriteFile(filepath.Join(bin, flavor.Binary), []byte("fixture, never executed"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Dir, "setup-record.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	before := snapshotInstallFixture(t, world)
	inv := invocation{json: true}
	_, err := readGuidedSetupCommand(root, world, inv)
	if err == nil || !strings.Contains(err.Error(), "setup record is invalid") {
		t.Fatalf("invalid setup record: %v", err)
	}
	var stdout, stderr bytes.Buffer
	if result := guidedSetupReportFailure(inv, &stdout, &stderr, err); result.status != 1 ||
		!strings.Contains(stdout.String(), `"code":"SETUP_ERROR"`) || stderr.Len() != 0 {
		t.Fatalf("invalid planning response: %+v %q / %q", result, &stdout, &stderr)
	}
	if after := snapshotInstallFixture(t, world); !reflect.DeepEqual(before, after) {
		t.Fatal("invalid record refusal changed the private fixture")
	}
}

func TestGuidedSetupSelectionRestoresTerminalBeforeConsent(t *testing.T) {
	for _, test := range []struct {
		name, keys string
		accepted   bool
	}{
		{name: "review", keys: " \rno\n", accepted: true},
		{name: "cancel", keys: "\x03yes\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := guidedExtensionPlan{{product: "remote", selected: true}, {product: "page", selected: true}}
			raw := false
			screen := upgradeTerminal{
				input: strings.NewReader(test.keys),
				enterRaw: func() (func() error, error) {
					raw = true
					return func() error { raw = false; return nil }, nil
				},
			}
			var stdout, stderr bytes.Buffer
			accepted, err := plan.choose(screen, &stdout)
			if err != nil || accepted != test.accepted || raw {
				t.Fatalf("selection = %t, raw = %t, error = %v", accepted, raw, err)
			}
			if !accepted {
				if screen.input.(*strings.Reader).Len() != len("yes\n") {
					t.Fatal("selection consumed the answer after cancellation")
				}
				return
			}
			if plan[0].selected || plan[1].selected || !strings.Contains(stdout.String(), "The page extension was unchecked because it needs Remote.") {
				t.Fatalf("dependency selection = %+v, output = %q", plan, &stdout)
			}
			approved, err := askGuidedSetupConsent(screen.input, &stdout, &stderr)
			if err != nil || approved || stderr.String() != "Apply all of this? [y/N] No changes made.\n" {
				t.Fatalf("consent = %t, output = %q, error = %v", approved, &stderr, err)
			}
		})
	}
}
