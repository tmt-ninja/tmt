//go:build darwin || linux

package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	read := func(previous *core.UsageCounterState, at uint64) *core.UsageCounterState {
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

// Maps native tool_only_or_empty_assistant_record_does_not_resurrect_earlier_final
// and transcript::only_a_regular_jsonl_file_under_the_root_is_read.
func TestPiLegacyFinalReadsOnlyTheNewestAssistantInTheBoundedSource(t *testing.T) {
	agent := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	project := filepath.Join(agent, "sessions", "project")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, "sample_session.jsonl")
	link := filepath.Join(project, "linked.jsonl")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	const ordinary = `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"First"},{"type":"thinking","text":"private"},{"type":"text","text":"Second"}]}}`
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(outside, ordinary)
	write(path, ordinary+"\n"+`{"type":"message","message":{"role":"user","content":[{"type":"text","text":"ignore"}]}}`+"\nnot json")
	want := &core.HookFinalText{Text: "First\nSecond", OriginalBytes: 12}
	for _, source := range []*string{nil, &path} {
		if got := ReadLegacyFinal(t.Context(), "session", source); got == nil || *got != *want {
			t.Fatalf("final = %+v, want %+v", got, want)
		}
	}
	for _, source := range []string{link, outside, filepath.Join(project, "missing.jsonl"), "sample_session.jsonl"} {
		if got := ReadLegacyFinal(t.Context(), "session", &source); got != nil {
			t.Fatalf("inadmissible explicit path %q selected a final: %+v", source, got)
		}
	}
	if got := ReadLegacyFinal(t.Context(), "unknown", nil); got != nil {
		t.Fatalf("foreign session supplied a final: %+v", got)
	}
	for _, content := range []string{`[{"type":"toolCall","text":"ignore"}]`, `[]`, `null`} {
		write(path, ordinary+"\n"+`{"type":"message","message":{"role":"assistant","content":`+content+`}}`)
		if got := ReadLegacyFinal(t.Context(), "session", &path); got != nil {
			t.Fatalf("newer assistant %s resurrected %+v", content, got)
		}
	}

	// The first tail fragment is discarded even when it happens to be JSON.
	write(path, "#"+ordinary+"\n"+strings.Repeat(" ", usage.TailLimit-len(ordinary)-1))
	if got := ReadLegacyFinal(t.Context(), "session", &path); got != nil {
		t.Fatalf("partial tail record supplied a final: %+v", got)
	}
	text := strings.Repeat("x", hookFinalLimit-2)
	payload, err := json.Marshal(text + "🦀tail")
	if err != nil {
		t.Fatal(err)
	}
	write(path, `{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":`+string(payload)+`}]}}`)
	want = &core.HookFinalText{Text: text, OriginalBytes: uint64(len(text + "🦀tail"))}
	if got := ReadLegacyFinal(t.Context(), "session", &path); got == nil || *got != *want {
		t.Fatal("final did not preserve the scalar boundary and original byte count")
	}
}
