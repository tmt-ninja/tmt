package storage

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A prompt's own usage reading is written in the prompt's transaction: the
// sampled state under the activity, the source and the sample, and a wake
// turn opened by the prompt measured from that sample (native
// consumption_history.rs :403-427, :455-456, :542-556; wake_turns.rs :49-83).
// A supplied sample that is not valid fails the whole prompt.
func TestPromptUsageSampleCommitsWithThePrompt(t *testing.T) {
	parallelStorageFixture(t)
	const sampledAt, promptAt = 11_900, 12_000
	state := &core.ResumeDriverState{Version: 4, JSON: `{"consumption":{"sequence":1}}`}
	reading := hookUsageReading(1, sampledAt, core.UsageTokens{InputTokens: 9, OutputTokens: 4, CachedInputTokens: 2})
	locator := "-workspace/session.jsonl"
	for _, tc := range []struct {
		name   string
		sample *core.PromptUsageSample
		// facts: [source locator, sampled_at_ms, latest output, buckets, wake baseline readAtMs].
		facts   string
		sampled bool
		invalid bool
	}{
		{name: "no sample", facts: `[null,null,null,0,null]`},
		{name: "a reading", sample: &core.PromptUsageSample{NextState: state, Reading: reading, Locator: &locator, ObservedAtMs: sampledAt},
			facts: `["-workspace/session.jsonl",11900,4,1,11900]`, sampled: true},
		{name: "a sampled gap without a counter", sample: &core.PromptUsageSample{NextState: state, Locator: &locator, ObservedAtMs: sampledAt},
			facts: `["-workspace/session.jsonl",11900,null,1,null]`, sampled: true},
		{name: "an invalid locator", sample: &core.PromptUsageSample{NextState: state, Reading: reading, Locator: new(""), ObservedAtMs: sampledAt},
			invalid: true},
		{name: "an empty state", sample: &core.PromptUsageSample{NextState: &core.ResumeDriverState{Version: 4}, Reading: reading,
			Locator: &locator, ObservedAtMs: sampledAt}, invalid: true},
		{name: "a state that is not a document", sample: &core.PromptUsageSample{
			NextState: &core.ResumeDriverState{Version: 4, JSON: `{"consumption":`}, Reading: reading,
			Locator: &locator, ObservedAtMs: sampledAt}, invalid: true},
		{name: "a state of an unsupported version", sample: &core.PromptUsageSample{
			NextState: &core.ResumeDriverState{Version: 9, JSON: state.JSON}, Reading: reading,
			Locator: &locator, ObservedAtMs: sampledAt}, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverClaude)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().AdoptInitialSession(adoption)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			// A handed-over request the prompt's turn carries: it opens a wake turn.
			seedPiPromptRequest(t, store, "woken", "request text", 10_000)
			before := resumeFixtureSnapshot(t, store, binding.IdentityID)
			event := ports.DigestPromptObservation{Expected: *before.PriorBinding, Runtime: adoption.Runtime,
				ProviderSession: adoption.ProviderSession, ObservedAtMs: promptAt, Prompt: new("a prompt"), Usage: tc.sample}
			err := store.Write(t.Context(), func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().ObserveDigestPrompt(event)
				if err == nil && !ok {
					t.Fatal("exact prompt refused")
				}
				return err
			})
			count := func(query string) (n int) {
				t.Helper()
				if err := store.db.QueryRowContext(t.Context(), query).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			if tc.invalid {
				if !errors.Is(err, errUsageEvidence) {
					t.Fatalf("invalid sample = %v, want errUsageEvidence", err)
				}
				if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(after, before) {
					t.Fatalf("a refused sample changed the remembered state: %+v", after)
				}
				if n := count(`SELECT (SELECT count(*) FROM consumption_sources)+(SELECT count(*) FROM consumption_buckets)+
					(SELECT count(*) FROM capture_batches)+(SELECT count(*) FROM wake_turns)+(SELECT count(*) FROM request_turns)`); n != 0 {
					t.Fatalf("a refused sample left %d rows of the prompt", n)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var facts string
			if err := store.db.QueryRowContext(t.Context(), `SELECT json_array(
				(SELECT locator FROM consumption_sources), (SELECT sampled_at_ms FROM consumption_sources),
				(SELECT json_extract(latest,'$.consumption.outputTokens') FROM consumption_sources),
				(SELECT count(*) FROM consumption_buckets),
				(SELECT json_extract(baseline,'$.readAtMs') FROM wake_turns WHERE started_ms=12000 AND ended_ms IS NULL))`).Scan(&facts); err != nil {
				t.Fatal(err)
			}
			if facts != tc.facts {
				t.Errorf("stored facts = %s, want %s", facts, tc.facts)
			}
			if n := count("SELECT count(*) FROM wake_turns"); n != 1 {
				t.Errorf("wake turns = %d, want the one this prompt opened", n)
			}
			after := resumeFixtureSnapshot(t, store, binding.IdentityID)
			if after.Selected == nil || after.Selected.State == nil {
				t.Fatal("the prompt left no remembered state")
			}
			_, activity, ok := loadActivityDocument(&after.Selected.State.JSON, &after.Selected.State.Version)
			if !ok || activity == nil || activity.State != "working" {
				t.Fatalf("activity after the prompt = %+v", activity)
			}
			if got := strings.Contains(after.Selected.State.JSON, `"consumption"`); got != tc.sampled {
				t.Errorf("remembered state holds the sampled consumption = %t, want %t: %s", got, tc.sampled, after.Selected.State.JSON)
			}
		})
	}
}
