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
		for _, tc := range []struct{ kind, mode, want string }{{"none", "enforce", "would_send"}, {"none", "observe", "observe"}, {"script", "enforce", "inactive"}, {"nl", "enforce", "inactive"}} {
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

func TestRuleTombstoneCommands(t *testing.T) {
	for _, op := range []string{"delete", "show", "list"} {
		args := []string{"rules", op, "--team", "core", "--json"}
		if op != "list" {
			args = append(args, "daily")
		}
		if op == "delete" {
			args = append(args, "--if-revision", "2", "--reason", "Removed")
		} else {
			args = append(args, "--all")
		}
		opts, err := parse(args)
		if err != nil {
			t.Fatal(err)
		}
		calls := 0
		client := coreClient{run: func(r invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
			calls++
			var req struct {
				Operation string
				Input     struct {
					Team, ID, Reason string
					All              bool
					IfRevision       uint64
				}
			}
			if json.Unmarshal(r.Input, &req) != nil || req.Operation != "digest.rules."+op || req.Input.Team != "core" || req.Input.All != (op != "delete") || op == "delete" && (req.Input.IfRevision != 2 || req.Input.Reason != "Removed" || req.Input.ID != "daily") {
				t.Fatalf("unexpected request %s", r.Input)
			}
			return &invoke.Output{Stdout: []byte(`{"items":[]}`)}, nil
		}}
		if _, fail := client.rules(t.Context(), opts); fail != nil || calls != 1 {
			t.Fatalf("%v calls %d", fail, calls)
		}
	}
	for _, args := range [][]string{{"delete", "daily"}, {"delete", "daily", "--reason", "gone", "--if-revision", "2", "--seat", "agent"}, {"list", "--identity", "owner"}, {"history", "daily", "--all"}} {
		if _, err := parse(append([]string{"rules", "--team", "core"}, args...)); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
