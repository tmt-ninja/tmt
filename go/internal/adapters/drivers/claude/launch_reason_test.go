package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// TestDigestLaunchRefusalsSayNativesReason holds the reason native prints
// after "session-only Digest hooks unavailable for this launch: " (tmt-cli
// run_command/run.rs :643-655), one row per sentence. dg is tmt-adapters
// drivers/claude/digest.rs, doc is setup/document.rs, mod is setup/mod.rs
// PlanError's Display (:112-121), pub is setup/publication.rs. The launch
// goes on with the original command in every row, as before; only the
// words are native's.
func TestDigestLaunchRefusalsSayNativesReason(t *testing.T) {
	owned := func(suffix string) string {
		return `{"hooks":[{"type":"command","command":"'/stable/` + flavor.Binary + `' __hook claude` + suffix + `","timeout":3}]}`
	}
	const (
		invalid     = "Provider settings must be valid JSON with unambiguous hook objects and arrays."
		edited      = "A TMT hook was edited or duplicated; preserve it and resolve the conflict before setup."
		unsupported = "This provider does not support lifecycle setup."
		sources     = "Ambiguous or unknown --setting-sources selection."
	)
	for _, row := range []struct {
		name   string
		global string
		args   []string
		want   string
	}{
		// dg :37-41.
		{"--bare", "", []string{"--bare"}, "The provider launch explicitly disables hooks."},
		{"--safe-mode", "", []string{"--safe-mode"}, "The provider launch explicitly disables hooks."},
		// dg :43-48: the value is the next argument, and there is none.
		{"--setting-sources without a value", "", []string{"--setting-sources"}, "--setting-sources requires a UTF-8 value."},
		// dg :54-63.
		{"an unknown source", "", []string{"--setting-sources=user,team"}, sources},
		{"two source selections", "", []string{"--setting-sources", "user", "--setting-sources=local"}, sources},
		// The next argument is the value whatever it is, also the separator.
		{"the separator as the source", "", []string{"--setting-sources", "--"}, sources},
		// dg :69-74.
		{"--settings without a value", "", []string{"--settings"}, "--settings requires UTF-8 settings."},
		// dg :80-85.
		{"two --settings", "", []string{"--settings", "{}", "--settings={}"}, "Multiple --settings values cannot be composed safely."},
		// dg :93-98.
		{"a settings file that is absent", "", []string{"--settings=absent.json"}, "The explicit settings file does not exist."},
		// pub read_regular_settings :117-119.
		{"a settings file that is not UTF-8", "", []string{"--settings=latin1.json"}, "Provider settings must be UTF-8 JSON."},
		// dg :101-103.
		{"inline settings over 1 MiB", "", []string{"--settings", `{"note":"` + strings.Repeat("x", settingsLimit) + `"}`},
			"Launch settings exceed 1 MiB."},
		// doc compose_launch_hooks :90-101, mod InvalidSettings and
		// UnsupportedProvider: a switch that is on, and one that is not a boolean.
		{"disableAllHooks on", "", []string{"--settings", `{"disableAllHooks":true}`}, unsupported},
		{"allowManagedHooksOnly on", "", []string{"--settings", `{"allowManagedHooksOnly":true}`}, unsupported},
		{"disableAllHooks not a boolean", "", []string{"--settings", `{"disableAllHooks":"yes"}`}, invalid},
		{"allowManagedHooksOnly null", "", []string{"--settings", `{"allowManagedHooksOnly":null}`}, invalid},
		{"the user's disableAllHooks on", `{"disableAllHooks":true}`, nil, unsupported},
		{"the user's switch not a boolean", `{"allowManagedHooksOnly":1}`, nil, invalid},
		// The launch settings are checked before the user's (:90).
		{"launch settings invalid and the user's switch on", `{"disableAllHooks":true}`, []string{"--settings", `{"disableAllHooks":0}`}, invalid},
		// doc object :14-40: not an object, a repeated name.
		{"settings that are not an object", "", []string{"--settings", `{"hooks":[]}`}, invalid},
		{"a repeated member", "", []string{"--settings", `{"hooks":{},"hooks":{}}`}, invalid},
		{"the user's settings are not JSON", `{`, nil, invalid},
		// doc owned :158-213, mod EditedHook.
		{"an edited hook", "", []string{"--settings", `{"hooks":{"Stop":[` + owned(" --changed") + `]}}`}, edited},
		{"a duplicated hook", "", []string{"--settings", `{"hooks":{"SessionStart":[` + owned("") + `,` + owned("") + `]}}`}, edited},
		{"the user's hook edited", `{"hooks":{"SessionEnd":[` + owned(" x") + `]}}`, nil, edited},
		// doc owned_event :147-153: every entry is read before the owned
		// ones are counted, so an entry that cannot be read comes first.
		{"two owned hooks, then an entry that is no object", "",
			[]string{"--settings", `{"hooks":{"SessionStart":[` + owned("") + `,` + owned("") + `,7]}}`}, invalid},
		// doc owned :171-190: and every handler before the candidates.
		{"an edited handler, then one whose command is no string", "",
			[]string{"--settings", `{"hooks":{"Stop":[{"hooks":[{"command":"'/stable/` + flavor.Binary + `' __hook claude x"},{"command":7}]}]}}`}, invalid},
		// doc append_event: an event that is not an array.
		{"an event that is not an array", "", []string{"--settings", `{"hooks":{"Notification":{}}}`}, invalid},
	} {
		t.Run(row.name, func(t *testing.T) {
			command, launcher, launch := claudeDigestLaunchFixture(t, row.global, row.args...)
			if err := os.WriteFile(filepath.Join(command.Dir, "latin1.json"), []byte("{\"a\":\"\xe9\"}"), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := AddDigestLaunchHooks(command, launcher, launch, false)
			if err == nil || err.Error() != row.want {
				t.Fatalf("reason = %v, want %q", err, row.want)
			}
		})
	}

	// The two that are about the caller, not the provider's settings.
	command, launcher, launch := claudeDigestLaunchFixture(t, "")
	// dg :19-23.
	if _, err := AddDigestLaunchHooks(command, "relative/"+flavor.Binary, launch, false); err == nil || err.Error() != "Invalid hook launcher." {
		t.Fatalf("relative launcher = %v", err)
	}
	if _, err := AddDigestLaunchHooks(command, launcher+"\n", launch, false); err == nil || err.Error() != "Invalid hook launcher." {
		t.Fatalf("launcher with a control character = %v", err)
	}
	// dg :24-26.
	launch.OwnerPID = 0
	if _, err := AddDigestLaunchHooks(command, launcher, launch, false); err == nil || err.Error() != "Invalid hook launch coordinates." {
		t.Fatalf("invalid coordinates = %v", err)
	}
}

// Native reads an option's value from the next argument whatever it is
// (drivers/claude/digest.rs :69-74) and replaces both words (:137-141), so
// "--settings" directly before "--" names a file called "--"; when one
// exists the separator leaves the command. Parity, pinned so that neither
// side is changed alone.
func TestDigestLaunchTakesTheSeparatorAsTheSettingsValue(t *testing.T) {
	command, launcher, launch := claudeDigestLaunchFixture(t, "", "--settings", "--", "prompt")
	if _, err := AddDigestLaunchHooks(command, launcher, launch, false); err == nil || err.Error() != "The explicit settings file does not exist." {
		t.Fatalf("no such file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(command.Dir, "--"), []byte(`{"note":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	prepared, err := AddDigestLaunchHooks(command, launcher, launch, false)
	if err != nil || len(prepared.Args) != 3 || prepared.Args[0] != "--settings" ||
		!strings.Contains(prepared.Args[1], `"note":1`) || prepared.Args[2] != "prompt" {
		t.Fatalf("composed = %q (%v)", prepared.Args, err)
	}
}

// The composed settings over the limit: setup/document.rs :117-119,
// PlanError::TooLarge.
func TestDigestLaunchRefusesComposedSettingsOverTheLimit(t *testing.T) {
	// Under the limit as given, over it once the hooks are added.
	padding := strings.Repeat("x", settingsLimit-len(`{"note":""}`))
	command, launcher, launch := claudeDigestLaunchFixture(t, "", "--settings", `{"note":"`+padding+`"}`)
	_, err := AddDigestLaunchHooks(command, launcher, launch, false)
	if err == nil || err.Error() != "Provider settings exceed the 1 MiB setup limit." {
		t.Fatalf("reason = %.120v", err)
	}
}
