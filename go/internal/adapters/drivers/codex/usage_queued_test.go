//go:build darwin || linux

package codex

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestCodexQueuedUsageRequiresTheAdmittedStopSource(t *testing.T) {
	root, provider := home.Root{Dir: t.TempDir()}, t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CODEX_HOME", provider)
	dir := filepath.Join(provider, "sessions", "2026", "10", "23")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "rollout-fixture-"+usageFixtureSession+".jsonl")
	retained := "2026/10/23/rollout-fixture-" + usageFixtureSession + ".jsonl"
	target := core.RuntimeUsageTarget{
		Driver: core.DriverCodex, Mode: core.ResumeRuntimeEmbedded, Fence: "durable",
		Session: usageFixtureSession, Locator: &retained,
		Binding: core.Binding{ID: "binding", IdentityID: "worker", Session: core.BindingSessionState{RuntimeState: "ended"}},
	}
	const message = "PRIVATE-FAKE-CODEX-MESSAGE-MUST-NOT-ESCAPE"
	writeUsageFixture(t, path, `{"type":"response_item","payload":{"type":"message","content":[{"text":"`+message+`"}]}}`+"\n"+usageFixtureLine(120, 25, 30))
	observe := func(source *string) *core.RuntimeUsageObservation {
		t.Helper()
		result, err := CollectQueuedUsage(t.Context(), root, target, source, 40)
		if err != nil {
			t.Fatal(err)
		}
		if result != nil {
			data, err := json.Marshal(result)
			if err != nil || strings.Contains(string(data), message) || !reflect.DeepEqual(result.Expected, target) {
				t.Fatal("queued Codex result exposed text or changed the durable target")
			}
		}
		return result
	}
	if got := observe(&path); got != nil {
		t.Fatal("unconsented queued Stop was sampled")
	}
	hooks, err := json.Marshal(map[string]any{"hooks": map[string]any{"Stop": []any{observerHook("'/fixture/tmt' __hook codex")}}})
	if err != nil {
		t.Fatal(err)
	}
	writeUsageFixture(t, filepath.Join(provider, "hooks.json"), string(hooks))
	result := observe(&path)
	if result == nil || result.Reading == nil || result.Reading.InputTokens != 120 ||
		result.Reading.OutputTokens != 25 || result.Reading.CachedInputTokens != 30 || result.NextState == nil || result.Locator == nil || *result.Locator != retained {
		t.Fatal("queued Codex Stop did not read its admitted metadata")
	}
	if gap := observe(nil); gap == nil || gap.Reading != nil || gap.Locator != nil {
		t.Fatal("missing Codex Stop path fell back to discovery or a live locator")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if gap := observe(&path); gap == nil || gap.Reading != nil || gap.Locator == nil || *gap.Locator != retained {
		t.Fatal("unreadable admitted Codex path was not a sampled gap")
	}
}
