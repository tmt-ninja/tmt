//go:build darwin || linux

package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestPiQueuedUsageUsesNewestExactFallbackWithoutMessageText(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	provider := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", provider)
	dir := filepath.Join(provider, "sessions", "project")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := core.RuntimeUsageTarget{
		Driver: "pi", Mode: "default", Session: "fixture-session", Fence: "durable-stop",
		Binding: core.Binding{ID: "binding", IdentityID: "worker", Session: core.BindingSessionState{RuntimeState: "ended"}},
	}
	const message = "PRIVATE-FAKE-PI-MESSAGE-MUST-NOT-ESCAPE"
	first := `{"type":"message","id":"old","message":{"role":"assistant","model":"claude-sonnet","content":"` + message +
		`","usage":{"input":30,"output":4,"cacheRead":2,"cacheWrite":1}}}` + "\n"
	next := strings.Replace(first, `"old"`, `"new"`, 1)
	latest := filepath.Join(dir, "recent_fixture-session.jsonl")
	for i, fixture := range []struct{ path, data string }{
		{filepath.Join(dir, "old_fixture-session.jsonl"), "not a measurement\n"},
		{latest, first},
		{filepath.Join(dir, "unrelated_other-session.jsonl"), "not a measurement\n"},
	} {
		if err := os.WriteFile(fixture.path, []byte(fixture.data), 0600); err != nil {
			t.Fatal(err)
		}
		at := time.Unix(int64(i+1), 0)
		if err := os.Chtimes(fixture.path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	observe := func(source *string, at uint64) *core.RuntimeUsageObservation {
		t.Helper()
		got, err := CollectQueuedUsage(t.Context(), root, target, source, at)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			body, err := json.Marshal(got)
			if err != nil || strings.Contains(string(body), message) || !reflect.DeepEqual(got.Expected, target) {
				t.Fatal("queued Pi observation disclosed text or changed its fence")
			}
		}
		return got
	}
	if got := observe(nil, 10); got != nil {
		t.Fatal("fallback ran without per-launch consent")
	}
	if err := os.WriteFile(filepath.Join(root.Dir, "setup-record.json"),
		[]byte(`{"version":1,"hooks":[],"perLaunch":[{"driver":"pi","usage":true}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	base := observe(nil, 10)
	if base == nil || base.Reading == nil || base.NextState == nil || base.Reading.InputTokens != 0 || base.Locator != nil {
		t.Fatal("exact Pi fallback did not establish baseline")
	}
	target.State = base.NextState
	if err := os.WriteFile(latest, []byte(first+next), 0600); err != nil {
		t.Fatal(err)
	}
	got := observe(&latest, 20)
	if got == nil || got.Reading == nil || got.Reading.InputTokens != 33 || got.Reading.OutputTokens != 4 ||
		got.Reading.CachedInputTokens != 2 || got.Locator == nil || *got.Locator != "project/recent_fixture-session.jsonl" {
		t.Fatal("explicit Pi Stop did not count the appended measurement")
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if gap := observe(&outside, 21); gap == nil || gap.Reading != nil || gap.Locator != nil {
		t.Fatal("invalid supplied path fell back to Pi discovery")
	}
}
