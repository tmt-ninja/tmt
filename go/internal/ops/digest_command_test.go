package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Ports of digest_command.rs tests.

func TestHumanDigestPolicyNamesTheMemberInsteadOfItsUUID(t *testing.T) {
	document := Obj("member", "worker", "identityId", cronWorker, "active", false)
	output := digestText(document, clistyle.Terminal{})
	if !strings.Contains(output, "worker: digest off") || strings.Contains(output, cronWorker) {
		t.Fatal(output)
	}
}

func TestDigestDurationSegmentsHaveCheckedPositiveBounds(t *testing.T) {
	for input, want := range map[string]uint64{"1s": 1000, "30m": 1_800_000, "1h30m": 5_400_000, "24h": digestMaxMS, "23h59m60s": digestMaxMS} {
		if got, err := digestDuration(input); err != nil || got != want {
			t.Fatal(input, got, err)
		}
	}
	for _, input := range []string{"", "0s", "0h0m", "-1m", "+1s", "1", "m", "1d", "1.5h", "1m 1s", "24h1s", "999999999999999999999999h", "1秒", "1h2"} {
		if _, err := digestDuration(input); err == nil || err.Code != "SQUAD_DIGEST_DURATION_INVALID" {
			t.Fatalf("%q: %v", input, err)
		}
	}
}

func TestMembersAmbiguousAndRetiredCallersNeverReachDigestWrites(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	for _, caller := range []string{cronWorker, "ambiguous", cronLead} {
		f.change(func(m *Object) {
			m.Set("caller", caller)
			retired := []any{}
			if caller == cronLead {
				retired = []any{cronLead}
			}
			m.Set("retired", retired)
		})
		for _, show := range []bool{false, true} {
			words := []string{"squad", "digest", "worker", "--squad", "product"}
			if !show {
				words = append(words, "30m")
			}
			matches, perr := Grammar(Version).Parse(words)
			if perr != nil {
				t.Fatal(perr)
			}
			if _, err := runDigestCommand(f.core, matches.Sub.Sub); err == nil || err.Code != "SQUAD_DIGEST_PERMISSION_DENIED" {
				t.Fatal(caller, show, err)
			}
		}
	}
	calls, _ := Arr(f.model().Get("calls"))
	for _, call := range calls {
		if operation, _ := Str(Path(call, "request", "operation")); strings.HasPrefix(operation, "digest.") {
			t.Fatal(Encode(call))
		}
	}
}

func TestPlanFieldsReadEveryFieldAndInheritRemovesIt(t *testing.T) {
	fields := Obj("state", "awake")
	for _, set := range [][2]string{{"receiving", "batch:15"}, {"sending", "leads"}, {"routine", "hold"}, {"talkLimit", "3"}, {"state", "inherit"}} {
		if problem := setPlanField(fields, set[0], set[1]); problem != "" {
			t.Fatal(set, problem)
		}
	}
	// serde_json removes by swapping the last member in.
	if got := Encode(fields); got != `{"talkLimit":3,"receiving":{"mode":"batch","intervalMs":900000},"sending":"leads","routine":"hold"}` {
		t.Fatal(got)
	}
	for _, bad := range [][2]string{{"receiving", "batch"}, {"receiving", "batch:0"}, {"talkLimit", "0"}, {"state", "busy"}, {"colour", "red"}} {
		if setPlanField(fields, bad[0], bad[1]) == "" {
			t.Fatal(bad)
		}
	}
}
