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

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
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

// Native allowance.rs::read and ClaudeLifecycle::sampled_consumption merge
// the ambient account and attach its opaque account only to history.
func TestClaudeUsageProjectsOnlySelectedAllowanceAndPreservesCounter(t *testing.T) {
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(world, "claude-work")
	root := home.Root{Dir: filepath.Join(world, "core")}
	t.Setenv("HOME", filepath.Join(world, "unused-home"))
	// ProviderEnvironment resolves a relative override from the physical cwd,
	// including when the shell's PWD spells the same directory through a link.
	cwd := filepath.Join(world, "physical", "sub")
	if err := os.MkdirAll(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(world, "alias")
	if err := os.Symlink(cwd, alias); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	t.Setenv("PWD", alias)
	t.Setenv("CLAUDE_CONFIG_DIR", "../../claude-work")
	source := filepath.Join(config, "projects", "fixture", "session.jsonl")
	store := filepath.Join(root.Dir, "claude", allowanceStoreName)
	for _, dir := range []string{filepath.Dir(store), filepath.Dir(source)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(source, `{"type":"assistant","message":{"id":"fixture","model":"claude-sonnet","usage":{"input_tokens":10,"output_tokens":2}}}`+"\n")
	write(filepath.Join(config, "settings.json"), fmt.Sprintf(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"'/fixture/%s' __hook claude","timeout":3}]}]}}`, flavor.Binary))
	const id = "fake-private-account"
	const decoy = "FAKE-SECRET-CONTENT"
	write(filepath.Join(config, "auth.json"), decoy)
	accountConfig := filepath.Join(config, ".claude.json")
	cache := func(observed, used uint64) {
		t.Helper()
		write(accountConfig, fmt.Sprintf(`{"oauthAccount":{"accountUuid":%q},"ignored":%q,"cachedUsageUtilization":{
			"accountUuid":%q,"fetchedAtMs":%d,"utilization":{"five_hour":{"utilization":%d,"resets_at":"2026-12-01T00:00:00Z"}}}}`,
			id, decoy, id, observed, used))
	}
	cache(30, 20)
	write(store, `{"version":2,"accounts":{"fake-private-account":{"provider":"claude","observedAtMs":35,"windows":[
			{"windowMinutes":300,"usedPercent":10,"resetsAtMs":1796083200000,"observedAtMs":25},
			{"windowMinutes":10080,"usedPercent":30,"resetsAtMs":1796083200000,"observedAtMs":35}
		]},"unrelated-account":{"provider":"claude","observedAtMs":39,"windows":[
			{"windowMinutes":300,"usedPercent":99,"resetsAtMs":1796083200000}
		]}}}`)
	target := core.RuntimeUsageTarget{
		Binding: core.Binding{ID: "binding", IdentityID: "worker", Session: core.BindingSessionState{RuntimeState: "ended"}},
		Driver:  core.DriverClaude, Mode: "default", Session: "session", Fence: "durable-stop",
	}
	sample := func(at uint64) *core.RuntimeUsageObservation {
		t.Helper()
		got, err := CollectQueuedUsage(t.Context(), root, target, &source, at)
		if err != nil || got == nil || got.NextState == nil {
			t.Fatalf("sample at %d = %+v, %v", at, got, err)
		}
		encoded, err := json.Marshal(got)
		if err != nil || strings.Contains(string(encoded), id) || strings.Contains(string(encoded), decoy) ||
			strings.Contains(got.NextState.JSON, `"account"`) {
			t.Fatal("sample exposed raw provider metadata or stored its account in driver state")
		}
		target.State = got.NextState
		return got
	}
	base := sample(40)
	if base.Reading == nil || base.Reading.RateLimits == nil {
		t.Fatal("selected allowance was not sampled")
	}
	_, account := allowanceAccount(id, "claude-work")
	limits := base.Reading.RateLimits
	if limits.Account == nil || *limits.Account != account || limits.ObservedAtMs != 35 ||
		len(limits.Windows) != 2 || limits.Windows[0].UsedPercent != 20 || limits.Windows[1].UsedPercent != 30 {
		t.Fatalf("wrong native account or per-window winners: %+v", limits)
	}
	remembered := usage.Previous(usage.Document(base.NextState)["consumption"])
	if remembered == nil || remembered.Value.RateLimits == nil || remembered.Value.RateLimits.Account != nil ||
		remembered.Value.RateLimits.Windows[0].ObservedAtMs != nil || remembered.Value.RateLimits.Windows[1].ObservedAtMs != nil {
		t.Fatal("remembered allowance did not use the native legacy window shape")
	}
	repeat := sample(45)
	if repeat.Reading == nil || repeat.Reading.Sequence != base.Reading.Sequence || repeat.NextState.JSON != base.NextState.JSON {
		t.Fatal("identical limits advanced the reading")
	}

	cache(50, 25)
	updated := sample(55)
	if updated.Reading == nil || updated.Reading.RateLimits == nil ||
		updated.Reading.Sequence != base.Reading.Sequence+1 || updated.Reading.ObservedAtMs != 55 ||
		updated.Reading.UsageTokens != base.Reading.UsageTokens || len(updated.Reading.DeltaByModel) != 0 ||
		updated.Reading.RateLimits.Windows[0].UsedPercent != 25 {
		t.Fatal("allowance-only change did not advance exactly once without tokens")
	}
	if err := os.Remove(accountConfig); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(config, "auth.json"), accountConfig); err != nil {
		t.Fatal(err)
	}
	refused := sample(60)
	if refused.Reading == nil || refused.Reading.RateLimits == nil || refused.Reading.RateLimits.Account != nil ||
		refused.NextState.JSON != updated.NextState.JSON {
		t.Fatal("unreadable account changed already observed windows")
	}
	if err := os.Remove(accountConfig); err != nil {
		t.Fatal(err)
	}
	missing := sample(65)
	if missing.Reading == nil || missing.Reading.RateLimits != nil ||
		missing.Reading.Sequence != updated.Reading.Sequence+1 || missing.Reading.UsageTokens != updated.Reading.UsageTokens {
		t.Fatal("missing config did not clear windows as an allowance-only observation")
	}
	// Native advance refuses an allowance-only change at the sequence ceiling.
	fields := usage.Document(missing.NextState)
	held := usage.Previous(fields["consumption"])
	held.Value.Sequence = usage.MaxInteger
	fields["consumption"] = usage.CounterDocument(held)
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	target.State = &core.ResumeDriverState{Version: missing.NextState.Version, JSON: string(raw)}
	cache(66, 26)
	overflow := sample(70)
	if overflow.Reading != nil || usage.Document(overflow.NextState)["consumption"] != nil {
		t.Fatal("allowance-only overflow published an unadvanceable counter")
	}
}
