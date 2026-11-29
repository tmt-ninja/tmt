package cli

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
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
