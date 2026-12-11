package install

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native's uninstall plan gathers its candidates as (driver, settings
// PATH), sorts and deduplicates them, and finds the recorded ones with
// `entry.settings == settings` (setup/removal.rs plan_hook_removal :44-57):
// two paths, so ordered and compared by components. Go sorted and compared
// their text: a recorded entry spelled with a doubled separator stood
// beside the provider's own as a second candidate, and "/h/.claude-work"
// came before "/h/.claude".
func TestHookRemovalCandidatesAreOrderedAndMatchedByPathComponentsAsNative(t *testing.T) {
	recorded := []usage.SetupHookConsent{
		{Driver: "claude", Settings: "/h/.claude-work/settings.json", Launcher: "/b/tmt"},
		{Driver: "claude", Settings: "/h/.claude//settings.json", Launcher: "/b/tmt"},
	}
	providers := []guidanceProvider{{agent: "claude", settings: "/h/.claude/settings.json"}, {agent: "codex", settings: "/h/.codex/hooks.json"}, {agent: "pi"}}
	got := hookRemovalCandidates(recorded, providers)
	// The stable sort keeps the recorded spelling, the first of the equals.
	want := []hookRemovalCandidate{
		{driver: "claude", settings: "/h/.claude//settings.json", recorded: true},
		{driver: "claude", settings: "/h/.claude-work/settings.json", recorded: true},
		{driver: "codex", settings: "/h/.codex/hooks.json"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates\n   got %+v\n  want %+v", got, want)
	}
}

// Native's upgrade offer drops the hooks of a provider whose settings file
// is already recorded, `entry.settings == hooks.change.path` on two paths
// (tmt-cli setup_command/guided/upgrade.rs :84-88). Go compared text, so a
// record spelled with a doubled separator was offered again.
func TestUpgradeOfferSkipsARecordedProviderByPathComponentsAsNative(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(world, "claude")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	provider := guidanceProvider{agent: "claude", settings: filepath.Join(config, "settings.json")}
	recorded := []usage.SetupHookConsent{{Driver: "claude", Settings: config + "//settings.json", Launcher: filepath.Join(world, "tmt")}}
	hooks, plan, err := readUpgradeHookScope(home.Root{Dir: filepath.Join(world, "state")}, provider, filepath.Join(world, "tmt"), recorded)
	if err != nil || hooks != nil || plan != nil {
		t.Fatalf("a recorded provider was offered: hooks %+v, plan %+v, %v", hooks, plan, err)
	}
}
