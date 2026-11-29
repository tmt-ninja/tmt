//go:build darwin || linux

package agy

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

func TestAgyQueuedUsageUsesCanonicalSessionWithoutMessageText(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	homedir, provider := t.TempDir(), t.TempDir()
	t.Setenv("HOME", homedir)
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", provider)
	config := filepath.Join(homedir, ".gemini", "config")
	if err := os.MkdirAll(config, 0700); err != nil {
		t.Fatal(err)
	}
	const session = "fixture-session"
	target := core.RuntimeUsageTarget{
		Driver: "agy", Mode: "default", Session: session, Fence: "durable-stop",
		Binding: core.Binding{ID: "binding", IdentityID: "worker", Session: core.BindingSessionState{RuntimeState: "ended"}},
	}
	relative := filepath.Join(session, ".system_generated", "logs", "transcript.jsonl")
	path := filepath.Join(provider, "brain", relative)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	const message = "PRIVATE-FAKE-AGY-MESSAGE-MUST-NOT-ESCAPE"
	first := `{"step_index":1,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","input_tokens":8,"output_tokens":2,"model":"gemini-4-argon","text":"` +
		message + `"}` + "\n"
	next := strings.Replace(first, `"step_index":1`, `"step_index":2`, 1)
	if err := os.WriteFile(path, []byte(first), 0600); err != nil {
		t.Fatal(err)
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
				t.Fatal("queued Agy observation disclosed text or changed its fence")
			}
		}
		return got
	}
	if got := observe(nil, 10); got != nil {
		t.Fatal("canonical transcript read without setup consent")
	}
	const hooks = `{"tmt":{"Stop":[{"type":"command","command":"'/private/example/tmt' __hook agy","timeout":3}]}}`
	if err := os.WriteFile(filepath.Join(config, "hooks.json"), []byte(hooks), 0600); err != nil {
		t.Fatal(err)
	}
	base := observe(nil, 10)
	if base == nil || base.Reading == nil || base.NextState == nil || base.Reading.InputTokens != 0 || base.Locator != nil {
		t.Fatal("canonical Agy fallback did not establish baseline")
	}
	target.State = base.NextState
	if err := os.WriteFile(path, []byte(first+next), 0600); err != nil {
		t.Fatal(err)
	}
	got := observe(&path, 20)
	if got == nil || got.Reading == nil || got.Reading.InputTokens != 8 || got.Reading.OutputTokens != 2 ||
		got.Locator == nil || *got.Locator != relative {
		t.Fatal("explicit Agy Stop did not count the appended measurement")
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	if gap := observe(&outside, 21); gap == nil || gap.Reading != nil || gap.Locator != nil {
		t.Fatal("invalid supplied path selected a canonical fallback")
	}
}
