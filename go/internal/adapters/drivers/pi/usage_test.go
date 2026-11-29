//go:build darwin || linux

package pi

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestPiUsageAttributesAssistantAndUsageDeltas(t *testing.T) {
	root := t.TempDir()
	const locator = "pi-session.jsonl"
	path := filepath.Join(root, locator)
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	read := func(previous *usage.State, at uint64) *usage.State {
		t.Helper()
		source, err := usage.ReadScopedSource(t.Context(), root, locator)
		if err != nil || source == nil {
			t.Fatalf("read source: %v", err)
		}
		result := usage.Appended(t.Context(), source, previous, at, piUsageMessage, true)
		if result == nil {
			t.Fatal("missing usage baseline")
		}
		return result
	}
	appendLine := func(line string) {
		t.Helper()
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.WriteString(line + "\n")
		closeErr := file.Close()
		if err != nil || closeErr != nil {
			t.Fatalf("append: %v, close: %v", err, closeErr)
		}
	}
	baseline := read(nil, 1000)
	if baseline.Value.InputTokens != 0 {
		t.Fatalf("initial input: %d", baseline.Value.InputTokens)
	}
	appendLine(`{"type":"message","id":"m1","message":{"role":"assistant","model":"claude-sonnet-4-5","usage":{"input":100,"output":25,"cacheRead":40,"cacheWrite":10}}}`)
	appendLine(`{"type":"message","id":"m2","message":{"role":"user","content":"next"}}`)
	initial := read(baseline, 1001)
	if initial.Value.UsageTokens != (core.UsageTokens{InputTokens: 150, OutputTokens: 25, CachedInputTokens: 40}) ||
		initial.Value.CacheWriteTokens == nil || *initial.Value.CacheWriteTokens != 10 ||
		initial.Value.ModelID == nil || *initial.Value.ModelID != "claude-sonnet-4-5" {
		t.Fatalf("assistant delta: %+v", initial.Value)
	}
	appendLine(`{"type":"usage","id":"u1","model":"gpt-5.4","usage":{"input":50,"output":12,"cacheRead":5}}`)
	next := read(initial, 1002)
	models := next.Value.DeltaByModel
	if next.Value.UsageTokens != (core.UsageTokens{InputTokens: 205, OutputTokens: 37, CachedInputTokens: 45}) ||
		next.Value.ModelID == nil || *next.Value.ModelID != "gpt-5.4" ||
		len(models) != 1 || models[0].ModelID != "gpt-5.4" ||
		models[0].UsageTokens != (core.UsageTokens{InputTokens: 55, OutputTokens: 12, CachedInputTokens: 5}) {
		t.Fatalf("usage delta: %+v", next.Value)
	}
}

func TestPiUsageSelectsNewestExactRegularSource(t *testing.T) {
	root := t.TempDir()
	for _, project := range []string{"a", "b"} {
		if err := os.Mkdir(filepath.Join(root, project), 0700); err != nil {
			t.Fatal(err)
		}
	}
	const old = "a/old_session.jsonl"
	const latest = "b/new_session.jsonl"
	for index, name := range []string{old, latest, "a/wrong_other.jsonl"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		at := time.Unix(int64(index+1), 0)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(latest, filepath.Join(root, "a/link_session.jsonl")); err != nil {
		t.Fatal(err)
	}
	chosen := old
	missing := "b/missing_session.jsonl"
	for _, tc := range []struct {
		locator *string
		want    string
	}{
		{nil, latest}, {&chosen, old}, {&missing, ""},
	} {
		source, err := piUsageSource(t.Context(), root, tc.locator, "session")
		if err != nil || tc.want == "" && source != nil ||
			tc.want != "" && (source == nil || source.Locator != tc.want) {
			t.Fatalf("locate %q: %+v, %v", tc.want, source, err)
		}
	}
}

func TestPiUsageRequiresExplicitPerLaunchConsent(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	if usage.PerLaunchAllowed(root, "pi") {
		t.Fatal("absent consent was accepted")
	}
	for _, tc := range []struct {
		record  string
		allowed bool
	}{
		{`{"version":1,"hooks":[],"perLaunch":[{"driver":"pi","usage":true}]}`, true},
		{`{"version":1,"hooks":[],"perLaunch":[{"driver":"pi","usage":false}]}`, false},
	} {
		if err := os.WriteFile(filepath.Join(root.Dir, "setup-record.json"), []byte(tc.record), 0600); err != nil {
			t.Fatal(err)
		}
		if got := usage.PerLaunchAllowed(root, "pi"); got != tc.allowed {
			t.Fatalf("consent = %v, want %v", got, tc.allowed)
		}
	}
}
