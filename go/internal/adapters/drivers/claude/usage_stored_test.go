package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// A prompt without a path that starts a woken turn is sampled from the
// stored locator (native provider_hook_command.rs :2847-2859): the path is
// the projects root joined with it, and it is taken only when that path
// gives the same locator back (sampling::located, runtime/sampling.rs
// :49-57). The reading is the one the payload's own path would give.
func TestClaudeStoredLocatorIsSampledLikeThePayloadsPath(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	config := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	dir := filepath.Join(config, "projects", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "session.jsonl")
	const line = `{"type":"assistant","requestId":"request-1","message":{"id":"one","model":"claude-sonnet","content":[],"usage":{"input_tokens":10,"output_tokens":3,"cache_read_input_tokens":2,"cache_creation_input_tokens":3}}}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	target := func(locator *string) core.RuntimeUsageTarget {
		return core.RuntimeUsageTarget{
			Binding: core.Binding{ID: "binding", IdentityID: "worker", Session: core.BindingSessionState{RuntimeState: "ended"}},
			Driver:  core.DriverClaude, Mode: "default", Session: "session", Fence: "fence", Locator: locator,
		}
	}
	stored := "fixture/session.jsonl"
	if got, err := CollectStoredUsage(t.Context(), root, target(&stored), 10); err != nil || got != nil {
		t.Fatalf("without consent = %+v, %v; want nothing", got, err)
	}
	observer := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/fixture/%s' __hook claude","timeout":3}]}]}}`, flavor.Binary)
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(observer), 0600); err != nil {
		t.Fatal(err)
	}
	fromPath, err := CollectQueuedUsage(t.Context(), root, target(&stored), &path, 10)
	if err != nil || fromPath == nil || fromPath.Reading == nil || fromPath.Locator == nil || *fromPath.Locator != stored {
		t.Fatalf("the payload's path = %+v, %v; the fixture gives no reading", fromPath, err)
	}
	got, err := CollectStoredUsage(t.Context(), root, target(&stored), 10)
	if err != nil || got == nil {
		t.Fatalf("the stored locator = %+v, %v; want a reading", got, err)
	}
	// The epoch is drawn per reading; everything else is the same.
	if got.Reading != nil && fromPath.Reading != nil {
		got.Reading.Epoch = fromPath.Reading.Epoch
	}
	got.NextState, fromPath.NextState = nil, nil
	if !reflect.DeepEqual(got, fromPath) {
		t.Errorf("the stored locator gives %+v\nthe payload's path gives %+v", got, fromPath)
	}
	for name, locator := range map[string]*string{
		"no stored locator":              nil,
		"a locator that leaves the root": new("../outside/session.jsonl"),
		"a locator that is not clean":    new("fixture/./session.jsonl"),
		"an absolute locator":            &path,
		"a locator that is not JSONL":    new("fixture/session.txt"),
	} {
		if got, err := CollectStoredUsage(t.Context(), root, target(locator), 10); err != nil || got != nil {
			t.Errorf("%s = %+v, %v; want nothing", name, got, err)
		}
	}
}
