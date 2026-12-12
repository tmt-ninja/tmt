//go:build darwin || linux

package agy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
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

func TestAgyStopLinkedSettings(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	user, provider := t.TempDir(), t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", provider)
	settings := filepath.Join(user, ".gemini", "config", "hooks.json")
	target := filepath.Join(t.TempDir(), "hooks.json")
	stop := StopCapture{Session: "linked-settings"}
	transcript := filepath.Join(provider, "brain", agySessionLocator(stop.Session))
	for _, file := range []string{settings, transcript} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(target, settings); err != nil {
		t.Fatal(err)
	}
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(transcript, `{"step_index":356,"type":"USER_INPUT","source":"USER_EXPLICIT"}
{"step_index":366,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","content":"answer"}
`)
	check := func(observer, consent bool) {
		t.Helper()
		if HasSetupStopObserver() != observer || StopUsageConsented(root) != consent {
			t.Fatalf("observer=%t consent=%t", HasSetupStopObserver(), StopUsageConsented(root))
		}
		got, err := ResolveStopFinal(t.Context(), root, stop)
		var want *core.HookFinalText
		if consent {
			want = &core.HookFinalText{Text: "answer", OriginalBytes: 6}
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("final=%+v want=%+v err=%v", got, want, err)
		}
	}
	check(false, false) // dangling
	if err := os.Symlink(settings, target); err != nil {
		t.Fatal(err)
	}
	check(false, false) // loop
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	check(false, false) // directory
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	write(target, `{"tmt":{"Stop":[]}}`)
	check(false, false)
	write(target, `{"tmt":{"Stop":[{"type":"command","command":"'/private/example/tmt' __hook agy","timeout":3}]}}`)
	// Installation detection still sees the hook, but neither group nor
	// world write access can authorize a transcript read through a link.
	for _, mode := range []os.FileMode{0620, 0602} {
		if err := os.Chmod(target, mode); err != nil {
			t.Fatal(err)
		}
		check(true, false)
	}
	if err := os.Chmod(target, 0600); err != nil {
		t.Fatal(err)
	}
	for _, allow := range []bool{true, false} {
		write(filepath.Join(root.Dir, "setup-record.json"), `{"version":1,"hooks":[{"driver":"agy","settings":`+strconv.Quote(settings)+`,"launcher":"/private/example/tmt","usage":`+strconv.FormatBool(allow)+`}]}`)
		check(true, allow)
	}
}

func TestAgyStopFinalFallbackUsesOnlyConsentedScopedTranscript(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	homedir, provider := t.TempDir(), t.TempDir()
	t.Setenv("HOME", homedir)
	t.Setenv("ANTIGRAVITY_APP_DATA_DIR", provider)
	brain := filepath.Join(provider, "brain")
	config := filepath.Join(homedir, ".gemini", "config")
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const old = `{"type":"PLANNER_RESPONSE","source":"MODEL","content":"older"}` + "\n"
	const latest = `{"type":"PLANNER_RESPONSE","source":"MODEL","content":"newest"}` + "\n"
	const foreign = `{"type":"PLANNER_RESPONSE","source":"USER","content":"never retained"}` + "\n"
	const tool = `{"type":"PLANNER_RESPONSE","source":"MODEL","tool_calls":[{}]}` + "\n"
	canonical := filepath.Join(brain, agySessionLocator("fixture-session"))
	write(canonical, old+latest+foreign+"invalid json\n")

	find := func(input StopCapture, want *core.HookFinalText) {
		t.Helper()
		got, err := ResolveStopFinal(t.Context(), root, input)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("fallback = %+v (%v), want %+v", got, err, want)
		}
	}
	text := func(value string) *core.HookFinalText {
		return &core.HookFinalText{Text: value, OriginalBytes: uint64(len(value))}
	}
	stop := StopCapture{Session: "fixture-session"}
	find(stop, nil)
	hooksPath := filepath.Join(config, "hooks.json")
	const hooks = `{"tmt":{"Stop":[{"type":"command","command":"'/private/example/tmt' __hook agy","timeout":3}]}}`
	write(hooksPath, hooks)
	find(stop, text("newest"))
	write(filepath.Join(root.Dir, "setup-record.json"), `{"version":1,"hooks":[{"driver":"agy","settings":`+
		strconv.Quote(hooksPath)+`,"usage":false}]}`)
	find(stop, nil)
	if err := os.Remove(filepath.Join(root.Dir, "setup-record.json")); err != nil {
		t.Fatal(err)
	}
	write(canonical, old+latest+tool)
	find(stop, nil)
	write(canonical, old)
	supplied := filepath.Join(brain, "supplied.jsonl")
	write(supplied, latest)
	stop.Transcript = &supplied
	find(stop, text("newest"))
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	write(outside, latest)
	link := filepath.Join(brain, "linked.jsonl")
	if err := os.Symlink(supplied, link); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{outside, link, "relative.jsonl", "", filepath.Join(brain, "missing.jsonl")} {
		stop.Transcript = &invalid
		find(stop, nil)
	}
	stop.Transcript = nil
	write(canonical, old+strings.Repeat("x", 1024*1024)+"\n"+foreign)
	find(stop, nil)
	write(canonical, old+strings.Repeat("x", 1024*1024)+"\n"+latest)
	find(stop, text("newest"))

	// A canceled read context would refuse I/O. Both short circuits win
	// without looking at setup, the locator, or the transcript.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	stop.Final = text("payload")
	if got, err := ResolveStopFinal(ctx, root, stop); err != nil || got != stop.Final {
		t.Fatalf("payload did not win before I/O: %+v, %v", got, err)
	}
	stop.Interrupted = true
	if got, err := ResolveStopFinal(ctx, root, stop); err != nil || got != nil {
		t.Fatalf("interrupt attempted fallback or kept payload: %+v, %v", got, err)
	}
}

func TestStopTranscriptNeverCrossesQueuedInput(t *testing.T) {
	const first = `{"step_index":40,"type":"USER_INPUT","source":"USER_EXPLICIT"}` + "\n"
	const next = `{"step_index":89,"type":"USER_INPUT","source":"USER_EXPLICIT"}` + "\n"
	const old = `{"type":"PLANNER_RESPONSE","source":"MODEL","content":"old"}` + "\n"
	const final = `{"step_index":88,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","content":"late"}` + "\n"
	const second = `{"step_index":90,"type":"PLANNER_RESPONSE","source":"MODEL","status":"DONE","content":"next"}` + "\n"
	pending := stopTranscript([]byte(old+first), nil)
	if pending.Final != nil || pending.InputStep == nil || *pending.InputStep != 40 {
		t.Fatalf("pending: %+v", pending)
	}
	for _, tail := range []string{old + first + final, old + first + final + next + second} {
		if got := stopTranscript([]byte(tail), pending.InputStep); got.Final == nil || got.Final.Text != "late" {
			t.Fatalf("missed final: %+v", got)
		}
	}
	for _, tail := range []string{old + first, old + first + next + second, final + next + second, old + first + strings.Replace(final, "DONE", "RUNNING", 1)} {
		if got := stopTranscript([]byte(tail), pending.InputStep); got.Final != nil {
			t.Fatalf("wrong turn: %+v", got.Final)
		}
	}
}
