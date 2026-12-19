package digestcmd

import (
	"encoding/json"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func TestTimerSimulationReadsOnly(t *testing.T) {
	opts, err := parse([]string{"rules", "try", "report", "--team", "core", "--seat", "worker", "--json"})
	if err != nil {
		t.Fatal(err)
	}
	for _, trigger := range []string{`{"kind":"timer"}`, `{"kind":"discipline","mode":"active"}`} {
		for _, tc := range []struct{ kind, mode, want string }{{"none", "enforce", "would_send"}, {"none", "observe", "observe"}, {"script", "enforce", "script_unapproved"}} {
			calls := 0
			client := coreClient{run: func(r invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
				calls++
				var req struct {
					Operation string
					Input     struct {
						Seat, Team, ID string
						DryRun         bool
					}
				}
				if json.Unmarshal(r.Input, &req) != nil || !req.Input.DryRun || req.Operation != "digest.rules.show" || req.Input.Seat != "worker" || req.Input.Team != "core" || req.Input.ID != "report" {
					t.Fatalf("unexpected call %s", r.Input)
				}
				return &invoke.Output{Stdout: []byte(`{"id":"report","mode":"` + tc.mode + `","enabled":true,"applicable":true,"trigger":` + trigger + `,"check":{"kind":"` + tc.kind + `"}}`)}, nil
			}}
			got, fail := client.rules(t.Context(), opts)
			want := `{"ruleId":"report","triggerId":"simulation","check":"` + tc.kind + `","sent":false,"reason":"` + tc.want + `"}`
			if fail != nil || string(got) != want || calls != 1 {
				t.Fatalf("got %s failure %v calls %d", got, fail, calls)
			}
		}
	}
}
