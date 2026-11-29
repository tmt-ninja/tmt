//go:build darwin || linux

package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestClaudeQueuedUsageUsesOnlyConsentedStopMetadata(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	config := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	dir := filepath.Join(config, "projects", "fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	target := core.RuntimeUsageTarget{
		Binding: core.Binding{ID: "binding", IdentityID: "worker", Session: core.BindingSessionState{RuntimeState: "ended"}},
		Driver:  core.DriverClaude, Mode: "default", Session: "session", Fence: "durable-stop",
	}
	path := filepath.Join(dir, "session.jsonl")
	retained := "fixture/session.jsonl"
	target.Locator = &retained
	const privateText = "FAKE-MESSAGE-TEXT-MUST-NOT-ESCAPE"
	line := func(id string, output int) string {
		return fmt.Sprintf(`{"type":"assistant","requestId":"request-%s","message":{"id":"%s","model":"claude-sonnet","content":[{"type":"text","text":"%s"}],"usage":{"input_tokens":10,"output_tokens":%d,"cache_read_input_tokens":2,"cache_creation_input_tokens":3}}}`+"\n", id, id, privateText, output)
	}
	if err := os.WriteFile(path, []byte(line("prior", 3)), 0600); err != nil {
		t.Fatal(err)
	}
	collect := func(source *string, at uint64) *core.RuntimeUsageObservation {
		t.Helper()
		got, err := CollectQueuedUsage(t.Context(), root, target, source, at)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			doc, err := json.Marshal(got)
			if err != nil || strings.Contains(string(doc), privateText) {
				t.Fatal("queued usage exposed fake message content")
			}
			if !reflect.DeepEqual(got.Expected, target) {
				t.Fatal("queued observation rewrote the durable fence")
			}
		}
		return got
	}
	if got := collect(&path, 10); got != nil {
		t.Fatal("unconsented Stop produced a reading")
	}
	observer := fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/fixture/%s' __hook claude","timeout":3}]}]}}`, flavor.Binary)
	if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(observer), 0600); err != nil {
		t.Fatal(err)
	}
	base := collect(&path, 10)
	if base == nil || base.NextState == nil || base.Reading == nil || base.Reading.InputTokens != 0 ||
		base.Locator == nil || *base.Locator != retained {
		t.Fatal("consented queued Stop did not establish its zero baseline")
	}
	target.State = base.NextState
	if err := os.WriteFile(path, []byte(line("prior", 3)+line("new", 4)), 0600); err != nil {
		t.Fatal(err)
	}
	got := collect(&path, 20)
	if got == nil || got.Reading == nil || got.Reading.InputTokens != 15 || got.Reading.OutputTokens != 4 ||
		got.Reading.CachedInputTokens != 2 || got.Reading.CacheWriteTokens == nil || *got.Reading.CacheWriteTokens != 3 {
		t.Fatal("queued Claude counter did not preserve the native appended delta")
	}
	outside := filepath.Join(t.TempDir(), "provider.jsonl")
	for _, source := range []*string{nil, &outside} {
		gap := collect(source, 21)
		if gap == nil || gap.Reading != nil || gap.NextState != nil || gap.Locator != nil {
			t.Fatal("missing or out-of-scope Stop source used another locator")
		}
	}
	missing := filepath.Join(dir, "missing.jsonl")
	gap := collect(&missing, 22)
	if gap == nil || gap.Reading != nil || gap.NextState != nil || gap.Locator == nil || *gap.Locator != "fixture/missing.jsonl" {
		t.Fatal("unreadable consented source was not an admitted gap")
	}
}
