package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestPiUIActivityKeepsMainPromptAndCaptureSeparate(t *testing.T) {
	for _, tc := range []struct {
		event string
		extra string
		kind  ports.PiActivityKind
		first bool
	}{
		{"ui_prompt_start", `,"startup_ready":true`, ports.PiActivityInputPrompt, true},
		{"ui_prompt_start", "", ports.PiActivityInputPrompt, false},
		{"ui_prompt_end", `,"idle":true`, ports.PiActivityTurnEnded, false},
		{"ui_prompt_end", `,"idle":false`, ports.PiActivityToolFinished, false},
		{"before_agent_start", "", "", false},
		{"agent_settled", "", "", false},
		{"model_select", `,"model":"fixture/model"`, "", false},
		{"session_start", "", "", false},
		{"session_shutdown", "", "", false},
	} {
		t.Run(tc.event+tc.extra, func(t *testing.T) {
			raw := []byte(`{"event":"` + tc.event + `","session_id":"fixture"` + tc.extra + `}`)
			event, ok := pi.DecodeHook(raw)
			if !ok || piUIActivity(event) != tc.kind || event.InitialPrompt != tc.first {
				t.Fatalf("routing = %q, initial prompt=%t (decoded=%t)", piUIActivity(event), event.InitialPrompt, ok)
			}
		})
	}
}

func TestPiSettledCaptureKeepsNativeAuthorityAndActivityOnly(t *testing.T) {
	runtime := core.ProcessIncarnation{PID: 24, StartIdentity: "start"}
	target := ports.PiHookTarget{Binding: core.Binding{ID: "binding"}, CaptureSelectionFingerprint: "captured"}
	event, ok := pi.DecodeHook([]byte(`{"event":"agent_settled","session_id":"fixture","session_file":"/fixture/pi-session","model":"fixture/model","final_text":"Answer"}`))
	if !ok {
		t.Fatal("fixture decode failed")
	}
	for _, tc := range []struct {
		name                                    string
		activityOnly, usageAllowed, interrupted bool
		wantFinal, wantUsage, wantSource        bool
	}{
		{"full", false, true, false, true, true, true},
		{"no consent", false, false, false, true, false, true},
		{"activity only", true, true, false, false, false, true},
		{"interrupted", false, true, true, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event.Turn.Interrupted = tc.interrupted
			got := piSettledPreparation(target, runtime, event, tc.activityOnly, tc.usageAllowed, 42)
			if got.Expected.ID != target.Binding.ID || got.CaptureSelectionFingerprint != target.CaptureSelectionFingerprint ||
				got.Runtime != runtime || got.Driver != "pi" || got.ProviderSession != event.Session ||
				got.Owner != (core.ProcessIncarnation{}) || got.Turn != nil || got.Continuation ||
				got.Interrupted != tc.interrupted || got.ObservedAtMs != 42 || got.Model == nil || *got.Model != event.Model {
				t.Fatalf("capture scope: %+v", got)
			}
			if (got.Final != nil) != tc.wantFinal || got.FollowUp.Usage != tc.wantUsage ||
				(got.FollowUp.Transcript != nil) != tc.wantSource {
				t.Fatalf("capture and follow-up: %+v", got)
			}
		})
	}
}

// Native observe_turn collects a fallback only for a consented Stop whose
// payload has no final. The existing capture preparation retains authority.
func TestPiSettledCaptureReadsLegacyFinalOnlyWithConsent(t *testing.T) {
	agent := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	project := filepath.Join(agent, "sessions", "project")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, "sample_session.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"message","message":{"role":"assistant","content":[{"type":"text","text":"Fallback"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	root := home.Root{Dir: t.TempDir()}
	store := struct {
		ports.Store
		*hookCaptureFixture
	}{hookCaptureFixture: &hookCaptureFixture{}}
	target := ports.PiHookTarget{Binding: core.Binding{ID: "binding"}, CaptureSelectionFingerprint: "captured"}
	runtime := core.ProcessIncarnation{PID: 24, StartIdentity: "start"}
	for _, tc := range []struct {
		name                               string
		consent, activityOnly, interrupted bool
		supplied, want                     string
	}{
		{"consented legacy", true, false, false, "", "Fallback"},
		{"no consent", false, false, false, "", ""},
		{"supplied wins", true, false, false, "Supplied", "Supplied"},
		{"activity only", true, true, false, "", ""},
		{"interrupted", true, false, true, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := `{"version":1,"hooks":[],"perLaunch":[]}`
			if tc.consent {
				record = `{"version":1,"hooks":[],"perLaunch":[{"driver":"pi","usage":true}]}`
			}
			if err := os.WriteFile(filepath.Join(root.Dir, "setup-record.json"), []byte(record), 0600); err != nil {
				t.Fatal(err)
			}
			turn := &pi.HookTurn{Interrupted: tc.interrupted}
			if tc.supplied != "" {
				turn.Final = &core.HookFinalText{Text: tc.supplied, OriginalBytes: uint64(len(tc.supplied))}
			}
			event := pi.Hook{Kind: pi.HookAgentSettled, Session: "session", SourcePath: &path, Turn: turn}
			store.input = ports.HookCapturePreparation{}
			if err := (application{}).capturePiSettled(t.Context(), root, store, target, nil, runtime, event, tc.activityOnly); err != nil {
				t.Fatal(err)
			}
			if store.input.Expected.ID != target.Binding.ID || store.input.Runtime != runtime ||
				store.input.FollowUp.Usage != (tc.consent && !tc.activityOnly && !tc.interrupted) {
				t.Fatalf("wrong capture scope: %+v", store.input)
			}
			got := store.input.Final
			if tc.want == "" && got != nil || tc.want != "" && (got == nil || got.Text != tc.want || got.OriginalBytes != uint64(len(tc.want))) {
				t.Fatalf("final = %+v, want %q", got, tc.want)
			}
		})
	}
}
