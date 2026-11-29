package storage

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func piPromptEvent(t *testing.T, store *Storage, key core.EndpointKey, now uint64, text *string) ports.PiPromptObservation {
	t.Helper()
	target := piHookTarget(t, store, key)
	return ports.PiPromptObservation{Expected: target.Binding, PreferencesFingerprint: target.PreferencesFingerprint,
		Owner: target.Binding.Session.LaunchOwner, Runtime: piFixtureRuntime, Session: "pi-one", Model: "fixture/model",
		ObservedAtMs: now, Prompt: text}
}

func observePiPromptFixture(t *testing.T, store *Storage, event ports.PiPromptObservation, want bool) {
	t.Helper()
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		changed, err := tx.Bindings().ObservePiPrompt(event)
		requireBindingChange(t, changed, err, want)
		return err
	})
}

func TestPiPromptlessTurnMatchesNativeStoredStateAndBatch(t *testing.T) {
	parallelStorageFixture(t)
	store, key := piUIFixture(t)
	handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
	event := piPromptEvent(t, store, key, 12_000, nil)
	observePiPromptFixture(t, store, event, true)
	assertDigestContinuation(t, store, true)
	var version uint16
	var doc, batch string
	if err := store.db.QueryRowContext(t.Context(), "SELECT driver_state_version,driver_state FROM identity_session_preferences").
		Scan(&version, &doc); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(t.Context(), `SELECT json_array(identity_id,binding_id,driver,session_id,runtime_pid,
		runtime_start,provider_turn,kept_owner_identity_id,
		created_ms=(SELECT closed_ms FROM capture_batches WHERE id='old-pi-capture'))
		FROM capture_batches WHERE closed_ms IS NULL`).Scan(&batch); err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/pi_prompt_native_rows.txt")
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%d %s\n%s\n", version, doc, batch)
	if got != string(want) {
		t.Fatalf("stored Pi promptless turn differs from native\nGo:\n%sNative:\n%s", got, want)
	}
	before := noticeChanges(t, store)
	observePiPromptFixture(t, store, event, false)
	observePiPromptFixture(t, store, piPromptEvent(t, store, key, 11_999, nil), false)
	observePiPromptFixture(t, store, piPromptEvent(t, store, key, 12_000, nil), false)
	requireNoNoticeWrites(t, store, before)
}

func seedPiPromptRequest(t *testing.T, store *Storage, request, text string, now uint64) {
	t.Helper()
	editResumeFixture(t, store, `INSERT INTO request_attempts(attempt_id,request_id,route_kind,recipient_identity_id,
		wait_active,status,inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,
		message_text,message_bytes,message_expires_at_ms,wake_state)
		VALUES (?,?,'inbox',?,0,'sent',0,0,?,20000,30000,?,? ,20000,'sent')`,
		"attempt-"+request, request, bindingOwnerID, now, text, len(text))
}

func TestPiPromptCorrelatesNativeInputsAndDigestAtomically(t *testing.T) {
	parallelStorageFixture(t)
	store, key := piUIFixture(t)
	editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", bindingOtherID)
	for _, request := range []string{"a-typed", "b-typed", "held-id", "ordinary"} {
		text := "not this prompt"
		if strings.HasSuffix(request, "typed") {
			text = " /keep review!\r\nheld-id "
		}
		seedPiPromptRequest(t, store, request, text, 10_000)
	}
	editResumeFixture(t, store, `INSERT INTO request_passthrough(request_id,delivered_at_ms,state)
		VALUES ('a-typed',10000,'pending'),('b-typed',10000,'pending')`)
	editResumeFixture(t, store, "UPDATE request_attempts SET wake_state='not_attempted' WHERE request_id='held-id'")
	editResumeFixture(t, store, `INSERT INTO wake_turns(identity_id,started_ms) VALUES(?,10000)`, bindingOwnerID)
	handOverDigestContinuation(t, store, digestTestChecklist, digestTestToken, core.DigestStateDelivered)
	handOverDigestContinuation(t, store, digestTestNext, digestTestNextToken, core.DigestStateDelivered)
	editResumeFixture(t, store, "UPDATE focus_checklists SET opportunity='idle' WHERE id=?", digestTestNext)
	editResumeFixture(t, store, `INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms,checklist_id)
		VALUES (?,'held-id','fyi','incoming',10000,?)`, bindingOwnerID, digestTestNext)
	editResumeFixture(t, store, `INSERT INTO capture_entries(identity_id,batch_id,kind,request_id,checklist_id,created_ms)
		VALUES (?,'old-pi-capture','input','held-id',?,10000)`, bindingOwnerID, digestTestNext)
	prompt := "/keep review！\nheld-id"
	event := piPromptEvent(t, store, key, 12_000, &prompt)
	owner := bindingOtherID
	event.KeepOwner = &owner

	// An error at the last boundary must roll back all earlier effects,
	// including the activity, new batch, bound input, wake, and confirmation.
	beforeCursor := roomFixtureCursor(t, store)
	beforePreferences := piStoredRow(t, store, "identity_session_preferences")
	editResumeFixture(t, store, `CREATE TRIGGER fail_pi_prompt BEFORE INSERT ON wake_turns
		BEGIN SELECT RAISE(ABORT,'fixture wake error'); END`)
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		changed, err := tx.Bindings().ObservePiPrompt(event)
		if changed {
			t.Fatal("faulted prompt reported a commit")
		}
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "fixture wake error") ||
		roomFixtureCursor(t, store) != beforeCursor || piStoredRow(t, store, "identity_session_preferences") != beforePreferences {
		t.Fatalf("prompt rollback: %v", err)
	}
	assertDigestContinuation(t, store, true)
	editResumeFixture(t, store, "DROP TRIGGER fail_pi_prompt")
	observePiPromptFixture(t, store, event, true)
	assertDigestContinuation(t, store, false)
	for _, check := range []struct {
		query, want string
	}{
		{`SELECT json_group_array(json_array(request_id,state,bound_session,bound_turn,bound_at_ms))
		 FROM (SELECT * FROM request_passthrough ORDER BY request_id)`, `[["a-typed","bound","pi-one",null,12000],["b-typed","pending",null,null,null]]`},
		{`SELECT json_group_array(json_array(request_id,started_ms,ended_ms)) FROM request_turns`, `[["ordinary",12000,null]]`},
		{`SELECT json_group_array(json_array(started_ms,ended_ms,baseline,measured))
		 FROM (SELECT * FROM wake_turns ORDER BY started_ms)`, `[[10000,12000,null,0],[12000,null,null,0]]`},
		{`SELECT json_group_array(request_id) FROM (SELECT request_id FROM capture_entries e JOIN capture_batches b
		 ON e.batch_id=b.id WHERE b.closed_ms IS NULL ORDER BY request_id)`, `["a-typed","held-id","ordinary"]`},
		{`SELECT json_array(confirmed_at_ms) FROM focus_checklists WHERE opportunity='idle'`, `[12000]`},
		{`SELECT json_array(kept_owner_identity_id) FROM capture_batches WHERE closed_ms IS NULL`, `[null]`},
	} {
		var got string
		if err := store.db.QueryRowContext(t.Context(), check.query).Scan(&got); err != nil || got != check.want {
			t.Fatalf("%s: %q %v, want %s", check.query, got, err, check.want)
		}
	}
}

func TestPiPromptReservesKeepOnlyForEligiblePerson(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		marked, occupied, full bool
		want                   bool
	}{
		{"unmarked", false, false, false, false},
		{"with admitted input", true, true, false, false},
		{"at capacity", true, false, true, false},
		{"eligible", true, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parallelStorageFixture(t)
			store, key := piUIFixture(t)
			if tc.marked {
				editResumeFixture(t, store, "INSERT INTO identity_metadata VALUES (?,'user','true')", bindingOtherID)
			}
			if tc.occupied {
				seedPiPromptRequest(t, store, "request-input", "input", 10_000)
			}
			if tc.full {
				editResumeFixture(t, store, `WITH RECURSIVE slots(x) AS (VALUES (1) UNION ALL SELECT x+1 FROM slots WHERE x<64)
					INSERT INTO recent_responses(identity_id,text,ended_ms,provider,truncated,expires_ms,original_bytes,kept_owner_identity_id)
					SELECT ?1,'kept',10000,'pi',0,20000,4,?2 FROM slots`, bindingOwnerID, bindingOtherID)
			}
			prompt, owner := "⚑\tQuestion?", bindingOtherID
			event := piPromptEvent(t, store, key, 12_000, &prompt)
			event.KeepOwner = &owner
			observePiPromptFixture(t, store, event, true)
			var kept *core.IdentityID
			if err := store.db.QueryRowContext(t.Context(), "SELECT kept_owner_identity_id FROM capture_batches WHERE closed_ms IS NULL").
				Scan(&kept); err != nil || (kept != nil) != tc.want || kept != nil && *kept != owner {
				t.Fatalf("keep owner = %v, %v, want eligibility %t", kept, err, tc.want)
			}
		})
	}
}
