package install

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
)

// Native tmt-adapters setup/record.rs sorts RecordedHooks by its derived
// order (:17-26; sort at :186 and :268), whose settings and launcher are
// PathBuf: by components. A second Claude configuration directory beside the
// default one is the case where the byte order differs.
func TestSetupRecordOrdersPathsByComponentsAsNative(t *testing.T) {
	hooks := []usage.SetupHookConsent{
		{Driver: "claude", Settings: "/h/.claude-work/settings.json", Launcher: "/l/tmt"},
		{Driver: "claude", Settings: "/h/.claude/settings.json", Launcher: "/l/tmt"},
		{Driver: "agy", Settings: "/h/z/hooks.json", Launcher: "/l/tmt"},
		{Driver: "claude", Settings: "/h/.claude/settings.json", Launcher: "/l-old/tmt"},
	}
	sortSetupHooks(hooks)
	for index, want := range []struct{ settings, launcher string }{
		{"/h/z/hooks.json", "/l/tmt"},
		{"/h/.claude/settings.json", "/l/tmt"},
		{"/h/.claude/settings.json", "/l-old/tmt"},
		{"/h/.claude-work/settings.json", "/l/tmt"},
	} {
		if hooks[index].Settings != want.settings || hooks[index].Launcher != want.launcher {
			t.Errorf("entry %d = %s with %s, want %s with %s", index, hooks[index].Settings, hooks[index].Launcher, want.settings, want.launcher)
		}
	}
}
