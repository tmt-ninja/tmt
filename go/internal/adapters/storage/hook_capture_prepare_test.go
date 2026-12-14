package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	sqlite3 "modernc.org/sqlite/lib"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
)

type busyHookCatalogPrepare struct {
	*sql.Conn
	cause error
}

func (c busyHookCatalogPrepare) PrepareContext(context.Context, string) (*sql.Stmt, error) {
	return nil, c.cause
}

func TestHookQueuePrepareBusyAllowsOneDirectCapture(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store, stop := capturePreparationFixture(t)
	queue := testHookOpen(t, home.Root{Dir: filepath.Dir(store.path), Database: store.path})
	stop.Turn = nil
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().ObserveDigestPrompt(ports.DigestPromptObservation{
			Expected: stop.Expected, Owner: stop.Owner, Runtime: stop.Runtime,
			ProviderSession: stop.ProviderSession, ObservedAtMs: stop.ObservedAtMs - 1,
		})
		requireBindingChange(t, ok, err, true)
		return nil
	})
	event, err := store.PrepareHookCapture(ctx, stop)
	if err != nil || event == nil || event.Capture == nil || event.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("prepare direct final = %+v, %v", event, err)
	}
	conn, err := queue.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fault := busyHookCatalogPrepare{Conn: conn, cause: &BusyError{cause: errors.New("private validation prepare failure")}}
	if err := validateHookCatalog(ctx, fault, false); !IsBusy(err) || errors.Is(err, ErrHookQueueUnavailable) {
		t.Errorf("write-time catalog validation should preserve BUSY: %v", err)
	}
	admission := validateOpenHookCatalog(ctx, fault)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(admission, ErrHookQueueUnavailable) || IsBusy(admission) {
		t.Fatalf("prepare BUSY did not select direct fallback: %v", admission)
	}
	first, err := store.CommitCapture(ctx, *event)
	if err != nil || first.Outcome != core.HookCaptureCommitted {
		t.Fatalf("direct final = %+v, %v", first, err)
	}
	replay, err := store.CommitCapture(ctx, *event)
	if err != nil || !reflect.DeepEqual(first, replay) {
		t.Fatalf("replay = %+v, %v; want %+v", replay, err, first)
	}
	var queued, receipts, finals int
	if err := queue.db.QueryRowContext(ctx, "SELECT count(*) FROM hook_writes WHERE event_id=?", event.ID).Scan(&queued); err != nil {
		t.Fatal(err)
	}
	if err := store.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM hook_capture_receipts WHERE event_id=?),
		(SELECT count(*) FROM recent_responses WHERE text=?)`, event.ID, stop.Final.Text).Scan(&receipts, &finals); err != nil {
		t.Fatal(err)
	}
	if queued != 0 || receipts != 1 || finals != 1 {
		t.Fatalf("published %d queue rows, %d receipts and %d finals", queued, receipts, finals)
	}
}

func TestHookWriterReserveScopesBusyTimeout(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	testStorageAt(t, root)
	store, err := OpenExistingCapture(t.Context(), root, 500*time.Millisecond)
	if err != nil || store == nil {
		t.Fatalf("open capture store: %v", err)
	}
	defer store.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	const reserve = 100 * time.Millisecond
	deadline, _ := ctx.Deadline()
	until := deadline.Add(-reserve)
	refused := errors.New("refused")
	for _, result := range []error{nil, refused} {
		before := time.Until(until).Milliseconds()
		err := store.Write(WithHookWriterReserve(ctx, reserve), func(tx ports.StoreTx) error {
			var ms int64
			if err := tx.(records).one("PRAGMA busy_timeout").Scan(&ms); err != nil {
				return err
			}
			if ms < time.Until(until).Milliseconds() || ms > before {
				t.Fatalf("writer used %d ms outside remaining budget", ms)
			}
			return result
		})
		if err != result {
			t.Fatalf("write = %v, want %v", err, result)
		}
		var restored int
		if err := store.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&restored); err != nil || restored != 500 {
			t.Fatalf("restored busy timeout = %d, %v", restored, err)
		}
	}
	err = store.Write(WithHookWriterReserve(ctx, 2*time.Second), func(ports.StoreTx) error {
		t.Fatal("write entered the commit reserve")
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("exhausted writer budget = %v", err)
	}
}

func TestHookWriteDiagnosticKeepsTransactionPhase(t *testing.T) {
	store := bindingFixture(t)
	ctx := t.Context()
	if _, err := store.db.ExecContext(ctx, `CREATE TABLE phase_probe(id TEXT,
		FOREIGN KEY(id) REFERENCES identities(id) DEFERRABLE INITIALLY DEFERRED)`); err != nil {
		t.Fatal(err)
	}
	tagged := WithHookWritePhase(ctx)
	cause := errors.New("private statement error")
	begin := func(context.Context, *sql.TxOptions) (*sql.Tx, error) { return nil, cause }
	check := func(err error, wantPhase string, wantCode int) {
		t.Helper()
		var failure *HookWriteFailure
		if !errors.As(err, &failure) {
			t.Fatalf("missing diagnostic phase: %v", err)
		}
		phase, class, code, spent := failure.Diagnostic()
		if phase != wantPhase || class != "unknown" || code != wantCode || spent {
			t.Fatalf("phase=%s class=%s code=%d spent=%t", phase, class, code, spent)
		}
	}
	check(transactOn(tagged, begin, false, nil), "begin", 0)
	check(transactOn(tagged, store.db.BeginTx, false, func(records) error { return cause }), "-", 0)
	check(transactOn(tagged, store.db.BeginTx, false, func(r records) error {
		_, err := r.exec("INSERT INTO phase_probe(id) VALUES ('missing-identity')")
		return err
	}), "commit", sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY)
	if err := transactOn(ctx, begin, false, nil); err != cause {
		t.Fatalf("ordinary transaction changed the error: %v", err)
	}
	for code, want := range map[int]string{
		sqlite3.SQLITE_BUSY: "busy", sqlite3.SQLITE_BUSY_SNAPSHOT: "busy",
		sqlite3.SQLITE_LOCKED: "locked", sqlite3.SQLITE_IOERR: "io",
		sqlite3.SQLITE_CONSTRAINT_TRIGGER: "unknown", sqlite3.SQLITE_READONLY: "not-writable",
	} {
		if got := hookWriteClass(code, cause); got != want {
			t.Errorf("SQLite code %d: got %q, want %q", code, got, want)
		}
	}
}

func TestIndependentClaudeDirectCaptureFencesAbsentBatch(t *testing.T) {
	parallelStorageFixture(t)
	for _, drift := range []string{"none", "batch", "selection"} {
		t.Run(drift, func(t *testing.T) {
			ctx := t.Context()
			store := bindingFixture(t)
			binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
			adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverClaude)
			writeBindingTest(t, store, func(tx ports.StoreTx) error {
				ok, err := tx.Bindings().AdoptInitialSession(adoption)
				requireBindingChange(t, ok, err, true)
				return nil
			})
			binding = *resumeFixtureSnapshot(t, store, binding.IdentityID).PriorBinding
			now := uint64(time.Now().UnixMilli())
			prompt := ports.DigestPromptObservation{Expected: binding, Runtime: adoption.Runtime,
				ProviderSession: adoption.ProviderSession, ObservedAtMs: now}
			observe := func() {
				writeBindingTest(t, store, func(tx ports.StoreTx) error {
					ok, err := tx.Bindings().ObserveDigestPrompt(prompt)
					requireBindingChange(t, ok, err, true)
					return nil
				})
			}
			observe()
			// A pre-upgrade Working turn can have no current input batch.
			editResumeFixture(t, store, "UPDATE capture_batches SET closed_ms=created_ms")
			var fingerprint string
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				var err error
				fingerprint, err = tx.Bindings().ReadCaptureSelectionFingerprint(binding.ID)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			p := ports.HookCapturePreparation{Expected: binding, Runtime: adoption.Runtime, Driver: core.DriverClaude,
				ProviderSession: adoption.ProviderSession, CaptureSelectionFingerprint: fingerprint, ObservedAtMs: now + 2,
				Final: &core.HookFinalText{Text: "answer", OriginalBytes: 6}}
			event, err := store.PrepareHookCapture(ctx, p)
			if err != nil || event == nil || !event.Capture.Provisional || event.Capture.Batch == nil {
				t.Fatalf("provisional event = %+v (%v)", event, err)
			}
			switch drift {
			case "batch":
				prompt.ObservedAtMs++
				observe()
			case "selection":
				editResumeFixture(t, store, "UPDATE identity_session_preferences SET preferred_harness='codex'")
			}
			wantOutcome, wantFinals := core.HookCaptureCommitted, 1
			if drift != "none" {
				wantOutcome, wantFinals = core.HookCaptureNotApplicable, 0
			}
			for range 2 {
				receipt, err := store.CommitIndependentDirectCapture(ctx, *event, p)
				if err != nil || receipt.Outcome != wantOutcome || receipt.BatchID != nil || receipt.EventID != event.ID {
					t.Fatalf("direct receipt = %+v (%v), want %s with no recorded batch", receipt, err, wantOutcome)
				}
			}
			var finals, provisionalRows, receipts int
			if err := store.db.QueryRowContext(ctx, `SELECT
				(SELECT count(*) FROM capture_entries e JOIN capture_batches b ON b.id=e.batch_id
					JOIN recent_responses f ON f.sequence=e.response_sequence WHERE e.kind='final' AND f.text='answer'
					AND b.driver='claude' AND b.binding_id=? AND b.closed_ms IS NULL),
				(SELECT count(*) FROM capture_batches WHERE id=?),
				(SELECT count(*) FROM hook_capture_receipts)`, binding.ID, event.Capture.Batch).Scan(&finals, &provisionalRows, &receipts); err != nil ||
				finals != wantFinals || provisionalRows != 0 || receipts != 1 {
				t.Fatalf("direct capture rows = %d finals, %d provisional batches, %d receipts (%v)", finals, provisionalRows, receipts, err)
			}
		})
	}
}

func TestIndependentCodexStopPreservesTheAdmittedTurn(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	ctx := t.Context()
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverCodex)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(adoption)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	binding = *resumeFixtureSnapshot(t, store, binding.IdentityID).PriorBinding
	now := uint64(time.Now().UnixMilli())
	observeCodexFixture(t, store, ports.CodexHookObservation{Expected: binding, Runtime: adoption.Runtime,
		Session: adoption.ProviderSession, Mode: core.ResumeRuntimeEmbedded, Kind: core.CodexHookTurnStarted,
		Turn: "exact-turn", ObservedAtMs: now}, true)
	var selection string
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		selection, err = tx.Bindings().ReadCaptureSelectionFingerprint(binding.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p := ports.HookCapturePreparation{Expected: binding, Runtime: adoption.Runtime, Driver: core.DriverCodex,
		ProviderSession: adoption.ProviderSession, CaptureSelectionFingerprint: selection, ObservedAtMs: now + 2,
		Turn: new("older-turn"), Final: &core.HookFinalText{Text: "answer", OriginalBytes: 6}}
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	stale, err := store.PrepareHookCapture(ctx, p)
	if err != nil || stale == nil || stale.Capture.Batch == nil || stale.Capture.Admitted != core.HookCaptureNoAdmittedStart {
		t.Fatalf("stale Stop event = %+v (%v)", stale, err)
	}
	for _, direct := range []bool{false, true} {
		// Distinct receipts exercise both ingestion and direct commit.
		event := *stale
		if direct {
			id, err := newStorageUUID()
			if err != nil {
				t.Fatal(err)
			}
			event.ID = core.HookEventID(id)
		}
		var receipt core.HookCaptureReceipt
		if direct {
			receipt, err = store.CommitIndependentDirectCapture(ctx, event, p)
		} else {
			receipt, err = store.CommitCapture(ctx, event)
		}
		if err != nil || receipt.Outcome != core.HookCaptureNoAdmittedStart || !equalOptionalText(receipt.BatchID, event.Capture.Batch) {
			t.Fatalf("direct=%t stale receipt = %+v (%v)", direct, receipt, err)
		}
		after := resumeFixtureSnapshot(t, store, binding.IdentityID)
		if after.Selected == nil || after.Selected.State == nil || *after.Selected.State != *before.Selected.State {
			t.Fatal("stale Stop changed the admitted turn")
		}
	}
	var finals int
	if err := store.db.QueryRowContext(ctx, "SELECT count(*) FROM recent_responses").Scan(&finals); err != nil || finals != 0 {
		t.Fatalf("stale Stop retained %d finals (%v)", finals, err)
	}
	p.Turn = new("exact-turn")
	exact, err := store.PrepareHookCapture(ctx, p)
	if err != nil || exact == nil || exact.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("exact Stop event = %+v (%v)", exact, err)
	}
	receipt, err := store.CommitIndependentDirectCapture(ctx, *exact, p)
	if err != nil || receipt.Outcome != core.HookCaptureCommitted || !equalOptionalText(receipt.BatchID, exact.Capture.Batch) {
		t.Fatalf("exact direct receipt = %+v (%v)", receipt, err)
	}
}

func TestAgyStopCaptureFencesRememberedModeBeforeEnqueue(t *testing.T) {
	store, _, input := agyActiveCaptureFixture(t)
	ctx := t.Context()
	input.ObservedAtMs = uint64(time.Now().UnixMilli())
	editResumeFixture(t, store, "UPDATE bindings SET launch_owner_pid=99,launch_owner_start_identity='agy-owner'")
	input.Owner = core.ProcessIncarnation{PID: 99, StartIdentity: "agy-owner"}
	input.Expected.Session.LaunchOwner = &input.Owner
	refreshSelection := func() {
		t.Helper()
		if err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			input.CaptureSelectionFingerprint, err = tx.Bindings().ReadCaptureSelectionFingerprint(input.Expected.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	refuse := func() {
		t.Helper()
		before := noticeChanges(t, store)
		if event, err := store.PrepareHookCapture(ctx, input); event != nil || err != nil {
			t.Fatalf("refused Agy Stop prepared capture: %+v, %v", event, err)
		}
		requireNoNoticeWrites(t, store, before)
	}
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='Invalid'")
	refreshSelection()
	refuse()
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='fixture-mode'")
	refreshSelection()
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='other-mode'")
	refuse()
	refreshSelection()
	event, err := store.PrepareHookCapture(ctx, input)
	if err != nil || event == nil || event.Capture == nil || event.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("exact Agy Stop with non-default mode: %+v, %v", event, err)
	}
	// Native current_turn fences the binding and batch after enqueue. The
	// final updates the current remembered state without restoring its mode.
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET runtime_mode='settlement-mode'")
	receipt, err := store.CommitCapture(ctx, *event)
	if err != nil || receipt.Outcome != core.HookCaptureCommitted {
		t.Fatalf("Agy Stop receipt = %+v, %v", receipt, err)
	}
	var mode, phase, final string
	if err := store.db.QueryRowContext(ctx, `SELECT runtime_mode,json_extract(driver_state,'$.activity.state'),
		(SELECT text FROM recent_responses) FROM identity_session_preferences`).Scan(&mode, &phase, &final); err != nil ||
		mode != "settlement-mode" || phase != "idle" || final != input.Final.Text {
		t.Fatalf("Agy Stop settled mode=%q, phase=%q, final=%q: %v", mode, phase, final, err)
	}
}

func TestRecordUnpublishedCaptureMatchesNativeDisposition(t *testing.T) {
	store, _, input := agyActiveCaptureFixture(t)
	input.ObservedAtMs = uint64(time.Now().UnixMilli())
	prepared, err := store.PrepareHookCapture(t.Context(), input)
	if err != nil || prepared == nil || prepared.Capture == nil || prepared.Capture.Batch == nil ||
		prepared.Capture.Provisional || prepared.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("prepared Agy final = %+v, %v", prepared, err)
	}
	batch := *prepared.Capture.Batch
	fresh := func() core.HookCaptureEvent {
		t.Helper()
		id, err := newStorageUUID()
		if err != nil {
			t.Fatal(err)
		}
		event, capture := *prepared, *prepared.Capture
		event.ID, event.Capture = core.HookEventID(id), &capture
		return event
	}
	publication := core.HookPublication{Status: core.HookPublicationUnpublished}
	record := func(event core.HookCaptureEvent, result core.HookPublication, cause error) error {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		return store.RecordUnpublishedCapture(ctx, event, result, cause)
	}
	row := func(query string, args ...any) string {
		t.Helper()
		var value string
		if err := store.db.QueryRowContext(t.Context(), query, args...).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	failureRows := func() string {
		return row(`SELECT json_group_array(json_array(batch_id,failure)) FROM
			(SELECT batch_id,failure FROM capture_entries WHERE kind='failure' ORDER BY sequence)`)
	}
	receiptRow := func(event core.HookCaptureEvent) string {
		return row(`SELECT COALESCE((SELECT json_array(identity_id,batch_id,outcome)
			FROM hook_capture_receipts WHERE event_id=?),'null')`, event.ID)
	}
	before := noticeChanges(t, store)
	for _, status := range []core.HookPublicationStatus{
		core.HookPublicationQueued, core.HookPublicationRecorded, core.HookPublicationUnknown,
	} {
		if err := record(fresh(), core.HookPublication{Status: status}, os.ErrPermission); err != nil {
			t.Fatal(err)
		}
	}
	for _, cause := range []error{nil, ErrHookQueueUnavailable} {
		if err := record(fresh(), publication, cause); err != nil {
			t.Fatal(err)
		}
	}
	noFinal, interrupted := fresh(), fresh()
	noFinal.Capture.Response = nil
	interrupted.Capture.Interrupted = true
	for _, event := range []core.HookCaptureEvent{noFinal, interrupted} {
		if err := record(event, publication, os.ErrPermission); err != nil {
			t.Fatal(err)
		}
	}
	requireNoNoticeWrites(t, store, before)

	busy := fresh()
	if err := record(busy, publication, &BusyError{cause: os.ErrPermission}); err != nil {
		t.Fatal(err)
	}
	wantFailures := row("SELECT json_array(json_array(?,'budget_timeout'))", batch)
	wantReceipt := row("SELECT json_array(?,?,'not_applicable')", busy.Capture.Identity, batch)
	if failureRows() != wantFailures || receiptRow(busy) != wantReceipt {
		t.Fatalf("busy disposition: failure=%s receipt=%s", failureRows(), receiptRow(busy))
	}
	before = noticeChanges(t, store)
	if err := record(busy, publication, os.ErrPermission); err != nil {
		t.Fatal(err)
	}
	requireNoNoticeWrites(t, store, before)

	// After preparation, the recorded batch no longer matches the runtime.
	// Native consumes the event receipt even though it cannot attribute an entry.
	editResumeFixture(t, store, "UPDATE capture_batches SET runtime_start='drifted' WHERE id=?", batch)
	drift := fresh()
	if err := record(drift, publication, os.ErrPermission); err != nil {
		t.Fatal(err)
	}
	if failureRows() != wantFailures || receiptRow(drift) != wantReceipt {
		t.Fatalf("drift disposition: failure=%s receipt=%s", failureRows(), receiptRow(drift))
	}
	// Native's disposition is recorded (nativegolden): the peer links the
	// native hook queue. The recording holds the receipt and failure rows
	// native left, with the run's identity and batch as marks.
	peer := nativegolden.Peer(t, "TMT_GO_UNPUBLISHED_CAPTURE_ORACLE")
	marks := []string{string(prepared.Capture.Identity), "<identity>", batch, "<batch>"}
	runNativeFailure := func(t *testing.T, event core.HookCaptureEvent) {
		t.Helper()
		body, err := json.Marshal(event)
		if err != nil {
			t.Fatal(err)
		}
		fixtureHome := t.TempDir()
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: peer, Args: []string{"unpublished-capture", store.path, string(body)}, Dir: fixtureHome,
			Env: []string{"HOME=" + fixtureHome, "XDG_CONFIG_HOME=" + fixtureHome,
				flavor.EnvHome + "=" + filepath.Join(fixtureHome, "state")},
			Timeout: 3 * time.Second, MaxOut: 4096,
		})
		if err != nil || result.ExitCode != 0 || string(result.Stdout) != "recorded\n" {
			t.Fatalf("native publication failure probe = %+v, %v", result, err)
		}
	}
	t.Run("native attribution drift", func(t *testing.T) {
		if !flavor.NativeCompatible {
			t.Skip("native's recorded side is the nativecompat build's")
		}
		got := nativegolden.Bytes(t, "rows", marks, func() []byte {
			event := fresh()
			runNativeFailure(t, event)
			return []byte(receiptRow(event) + "\n" + failureRows() + "\n")
		})
		if want := receiptRow(drift) + "\n" + wantFailures + "\n"; string(got) != want {
			t.Fatalf("native drift rows = %q, Go %q", got, want)
		}
	})
	editResumeFixture(t, store, "UPDATE capture_batches SET runtime_start=? WHERE id=?", prepared.Capture.Start, batch)

	unbatched := fresh()
	unbatched.Capture.Provisional = true
	if err := record(unbatched, publication, os.ErrPermission); err != nil {
		t.Fatal(err)
	}
	wantFailures = row("SELECT json_insert(?,'$[#]',json_array(NULL,'storage_error'))", wantFailures)
	wantUnbatched := row("SELECT json_array(?,NULL,'not_applicable')", unbatched.Capture.Identity)
	if failureRows() != wantFailures || receiptRow(unbatched) != wantUnbatched {
		t.Fatalf("unbatched disposition: failure=%s receipt=%s", failureRows(), receiptRow(unbatched))
	}
	stale := fresh()
	stale.Capture.Batch = nil
	stale.Capture.Start = "old runtime"
	if err := record(stale, publication, os.ErrPermission); err != nil {
		t.Fatal(err)
	}
	if failureRows() != wantFailures || receiptRow(stale) != wantUnbatched {
		t.Fatalf("unbatched drift: failure=%s receipt=%s", failureRows(), receiptRow(stale))
	}

	rollback := fresh()
	editResumeFixture(t, store, `CREATE TRIGGER fail_unpublished_receipt BEFORE INSERT ON hook_capture_receipts
		BEGIN SELECT RAISE(ABORT,'fixture receipt failure'); END`)
	if err := record(rollback, publication, os.ErrPermission); err == nil {
		t.Fatal("receipt trigger accepted the disposition")
	}
	editResumeFixture(t, store, "DROP TRIGGER fail_unpublished_receipt")
	if failureRows() != wantFailures || receiptRow(rollback) != "null" {
		t.Fatalf("receipt refusal left durable changes: failure=%s receipt=%s", failureRows(), receiptRow(rollback))
	}

	committed := fresh()
	got, err := store.CommitCapture(t.Context(), committed)
	if err != nil || got.Outcome != core.HookCaptureCommitted {
		t.Fatalf("retained final seed = %+v, %v", got, err)
	}
	committedRow := receiptRow(committed)
	before = noticeChanges(t, store)
	if err := record(committed, publication, os.ErrPermission); err != nil {
		t.Fatal(err)
	}
	requireNoNoticeWrites(t, store, before)
	t.Run("native committed receipt wins after direct error", func(t *testing.T) {
		if !flavor.NativeCompatible {
			t.Skip("native's recorded side is the nativecompat build's")
		}
		receipt := func() string {
			return row(`SELECT json_array(event_id,identity_id,batch_id,outcome,committed_ms)
				FROM hook_capture_receipts WHERE event_id=?`, committed.ID)
		}
		got := nativegolden.Bytes(t, "rows", marks, func() []byte {
			original := receipt()
			runNativeFailure(t, committed)
			kept := "kept"
			if after := receipt(); after != original {
				kept = "replaced " + after
			}
			return []byte(kept + "\n" + failureRows() + "\n")
		})
		if want := "kept\n" + wantFailures + "\n"; string(got) != want {
			t.Fatalf("native direct receipt rows = %q, want %q", got, want)
		}
	})
	duplicate := fresh()
	if err := record(duplicate, publication, os.ErrPermission); err != nil {
		t.Fatal(err)
	}
	if receiptRow(committed) != committedRow || receiptRow(duplicate) != wantReceipt || failureRows() != wantFailures {
		t.Fatalf("retained duplicate: original=%s duplicate=%s failures=%s",
			receiptRow(committed), receiptRow(duplicate), failureRows())
	}
}

func capturePreparationFixture(t testing.TB) (*Storage, ports.HookCapturePreparation) {
	t.Helper()
	ctx := t.Context()
	store := testStorage(t)
	if _, err := store.db.ExecContext(ctx, `INSERT INTO identities
		(id,name,canonical_name,lifetime,created_at,updated_at)
		VALUES (?1,'Fixture','fixture','saved','1000','1000');
		INSERT INTO bindings
		(id,identity_id,transport,server_id,socket_path,server_pid,server_start_time,
		 pane_id,pane_pid,bound_at,last_verified_at,runtime_state,last_transition,runtime_pid,
		 runtime_start_identity,observed_provider_session_id,launch_owner_pid,launch_owner_start_identity)
		VALUES (?2,?1,'tmux','server-id','/tmp/fixture.sock',456,'server-start','%1',789,'1000','1000',
		 'running','started',120,'runtime-start','saved-session',119,'owner-start');
		INSERT INTO identity_session_preferences
		(identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id,driver_state,driver_state_version)
		VALUES (?1,'claude','claude','default','saved-session',
		 '{"activity":{"session":"saved-session","pid":120,"start":"runtime-start","turn":"fixture-turn","state":"working","sinceMs":9000,"lastActivityMs":9000}}',3)`,
		bindingOwnerID, bindingID1); err != nil {
		t.Fatal(err)
	}
	var binding *core.Binding
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		binding, err = tx.Bindings().FindByIdentity(bindingOwnerID)
		return err
	}); err != nil || binding == nil || binding.Session.LaunchOwner == nil || binding.Session.Runtime == nil {
		t.Fatalf("binding fixture = %+v, %v", binding, err)
	}
	turn := "fixture-turn"
	return store, ports.HookCapturePreparation{Expected: *binding, Owner: *binding.Session.LaunchOwner,
		Runtime: *binding.Session.Runtime, Driver: core.DriverClaude, ProviderSession: "saved-session", Turn: &turn,
		Final: &core.HookFinalText{Text: "a captured final", OriginalBytes: 16}, ObservedAtMs: uint64(time.Now().UnixMilli())}
}

func TestOpenExistingCaptureRequiresCurrentRegularDatabase(t *testing.T) {
	ctx := t.Context()
	root := testRoot(t)
	if store, err := OpenExistingCapture(ctx, root, 0); err != nil || store != nil {
		t.Fatalf("missing hook store = %v, %v", store, err)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("missing hook store provisioned a home: %v", err)
	}

	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root.Dir, "other.db")
	if err := os.WriteFile(file, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, root.Database); err != nil {
		t.Fatal(err)
	}
	if store, err := OpenExistingCapture(ctx, root, 0); err == nil || store != nil {
		t.Fatalf("capture store linked to an incompatible file = %v, %v", store, err)
	}
	assertFootprintFile(t, file, []byte("untouched"))

	older := testRoot(t)
	writeFootprintFixture(t, older.Dir, filepath.Base(older.Database), "")
	db := openFootprintFixture(t, older.Database)
	if _, err := db.Exec("CREATE TABLE fixture(data TEXT)"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(older.Database)
	if err != nil {
		t.Fatal(err)
	}
	if store, err := OpenExistingCapture(ctx, older, 0); err == nil || store != nil {
		t.Fatalf("incompatible capture store = %v, %v", store, err)
	}
	assertFootprintFile(t, older.Database, before)
	if _, err := os.Lstat(filepath.Join(older.Dir, hookQueueFilename)); !os.IsNotExist(err) {
		t.Fatalf("incompatible capture store provisioned a queue: %v", err)
	}
}

func TestOpenHookFlusherRequiresExistingSchemaAndKeepsDefaultClose(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	root := testRoot(t)
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if flusher, err := OpenHookFlusher(ctx, root); err == nil || flusher != nil {
		t.Fatalf("missing flusher database = %v, %v", flusher, err)
	}
	if _, err := os.Lstat(root.Database); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("flusher provisioned its database: %v", err)
	}
	if err := os.WriteFile(root.Database, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if flusher, err := OpenHookFlusher(ctx, root); err == nil || flusher != nil {
		t.Fatalf("empty flusher database = %v, %v", flusher, err)
	}
	assertFootprintFile(t, root.Database, nil)

	current := testRoot(t)
	seedCurrentStorage(t, current)
	linked := testRoot(t)
	if err := os.Mkdir(linked.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(current.Database, linked.Database); err != nil {
		t.Fatal(err)
	}
	if flusher, err := OpenHookFlusher(ctx, linked); err == nil || flusher != nil {
		t.Fatalf("symlink leaf admitted by flusher: %v, %v", flusher, err)
	}

	alias := testRoot(t)
	if err := os.Symlink(current.Dir, alias.Dir); err != nil {
		t.Fatal(err)
	}
	flusher, err := OpenHookFlusher(ctx, alias)
	if err != nil || flusher == nil {
		t.Fatalf("flusher using a directory alias = %v, %v", flusher, err)
	}
	defer flusher.Close()
	writeBindingTest(t, flusher, func(tx ports.StoreTx) error {
		return tx.Identities().Insert(core.Identity{
			ID: bindingOwnerID, Name: "Flusher", CanonicalName: "flusher", Lifetime: core.LifetimeSaved,
		}, 1000)
	})
	if info, err := os.Stat(current.Database + "-wal"); err != nil || info.Size() == 0 {
		t.Fatalf("flusher did not write WAL frames: %v, %v", info, err)
	}
	if err := flusher.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(current.Database + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("default flusher close left %s: %v", suffix, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(current.Dir, hookQueueFilename)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("flusher provisioned a queue: %v", err)
	}
}

func TestProviderHookOpenAndPreparationFollowDatabaseLink(t *testing.T) {
	parallelStorageFixture(t)
	store, input := capturePreparationFixture(t)
	ctx := t.Context()
	linked := testRoot(t)
	if err := os.Mkdir(linked.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(store.path, linked.Database); err != nil {
		t.Fatal(err)
	}
	hook, err := OpenExistingCapture(ctx, linked, 0)
	if err != nil || hook == nil {
		t.Fatalf("provider hook open through link = %v, %v", hook, err)
	}
	defer hook.Close()
	before := roomFixtureCursor(t, store)
	prepared, err := hook.PrepareHookCapture(ctx, input)
	if err != nil || prepared == nil || prepared.Capture == nil || prepared.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("capture preparation through link = %+v, %v", prepared, err)
	}
	if got := roomFixtureCursor(t, store); got != before {
		t.Fatalf("capture preparation advanced cursor from %d to %d", before, got)
	}
}

func TestPrepareHookCaptureFencesExactLaunchAndCommitsFinal(t *testing.T) {
	parallelStorageFixture(t)
	store, input := capturePreparationFixture(t)
	ctx := t.Context()
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	hook, err := OpenExistingCapture(ctx, root, 0)
	if err != nil || hook == nil {
		t.Fatalf("existing hook store = %v, %v", hook, err)
	}
	defer hook.Close()
	for _, drift := range []func(*ports.HookCapturePreparation){
		func(p *ports.HookCapturePreparation) { p.Expected.ID = bindingID2 },
		func(p *ports.HookCapturePreparation) { p.Owner.PID++ },
		func(p *ports.HookCapturePreparation) { p.Runtime.StartIdentity = "replacement-runtime" },
		func(p *ports.HookCapturePreparation) { p.ProviderSession = "replacement-session" },
		func(p *ports.HookCapturePreparation) { p.Driver = core.DriverCodex },
	} {
		wrong := input
		drift(&wrong)
		if event, err := hook.PrepareHookCapture(ctx, wrong); err != nil || event != nil {
			t.Fatalf("drifted hook preparation = %+v, %v", event, err)
		}
	}
	path := "ignored transcript path"
	input.FollowUp.Transcript = &path
	var event *core.HookCaptureEvent
	if err := store.transact(ctx, false, func(r records) error {
		// BEGIN IMMEDIATE is already held by this other connection.
		var err error
		event, err = hook.PrepareHookCapture(ctx, input)
		return err
	}); err != nil || event == nil || event.Capture == nil || event.Capture.Admitted != core.HookCaptureCommitted ||
		!event.Capture.Provisional || event.Capture.Batch == nil || event.FollowUp.Transcript != nil {
		t.Fatalf("prepared capture = %+v, %v", event, err)
	}
	var batches, receipts int
	if err := store.db.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM capture_batches),(SELECT COUNT(*) FROM hook_capture_receipts)").
		Scan(&batches, &receipts); err != nil || batches != 0 || receipts != 0 {
		t.Fatalf("preparation wrote batches=%d receipts=%d, %v", batches, receipts, err)
	}
	receipt, err := hook.CommitCapture(ctx, *event)
	if err != nil || receipt.Outcome != core.HookCaptureCommitted || receipt.BatchID == nil || *receipt.BatchID != *event.Capture.Batch {
		t.Fatalf("commit = %+v, %v", receipt, err)
	}
	repeat, err := hook.CommitCapture(ctx, *event)
	if err != nil || repeat.EventID != receipt.EventID || repeat.CommittedAtMs != receipt.CommittedAtMs || repeat.Outcome != receipt.Outcome {
		t.Fatalf("exact replay = %+v, %v", repeat, err)
	}
	var final, phase string
	if err := store.db.QueryRowContext(ctx, `SELECT (SELECT text FROM recent_responses),
		json_extract(driver_state,'$.activity.state') FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).
		Scan(&final, &phase); err != nil || final != input.Final.Text || phase != "idle" {
		t.Fatalf("durable final %q, phase %q, %v", final, phase, err)
	}

	input.Final = nil
	next, err := hook.PrepareHookCapture(ctx, input)
	if err != nil || next == nil || next.Capture.Admitted != core.HookCaptureDuplicate ||
		next.Capture.Provisional || !equalOptionalText(next.Capture.Batch, receipt.BatchID) {
		t.Fatalf("ordinary duplicate = %+v, %v", next, err)
	}
	input.Continuation = true
	if next, err = hook.PrepareHookCapture(ctx, input); err != nil || next == nil || next.Capture.Admitted != core.HookCaptureNotApplicable {
		t.Fatalf("replayed continuation = %+v, %v", next, err)
	}
	input.ObservedAtMs++
	if next, err = hook.PrepareHookCapture(ctx, input); err != nil || next == nil || next.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("strictly later continuation = %+v, %v", next, err)
	}
	otherTurn := "other-turn"
	input.Turn = &otherTurn
	if next, err = hook.PrepareHookCapture(ctx, input); err != nil || next == nil || next.Capture.Admitted != core.HookCaptureNoAdmittedStart {
		t.Fatalf("different turn = %+v, %v", next, err)
	}
	input.Interrupted = true
	if next, err = hook.PrepareHookCapture(ctx, input); err != nil || next == nil || next.Capture.Admitted != core.HookCaptureNotApplicable {
		t.Fatalf("interrupted different turn = %+v, %v", next, err)
	}
}

// An admitted distinct final in the current batch still settles a bound
// passthrough when ordinary Stop leaves the driver activity at Idle.
func TestClaudeIdleStopSettlesBoundPassthroughMatchesNative(t *testing.T) {
	parallelStorageFixture(t)
	for _, peer := range []string{"Go", "native"} {
		t.Run(peer, func(t *testing.T) {
			native := os.Getenv("TMT_GO_PARITY_NATIVE")
			if peer == "native" && (!flavor.NativeCompatible || native == "") {
				t.Skip("native capture oracle not configured")
			}
			ctx := t.Context()
			store, stop := capturePreparationFixture(t)
			stop.Turn = nil
			editResumeFixture(t, store, `UPDATE identity_session_preferences
                SET driver_state=json_set(driver_state,'$.activity.turn',NULL) WHERE identity_id=?`, bindingOwnerID)
			prepare := func() core.HookCaptureEvent {
				t.Helper()
				event, err := store.PrepareHookCapture(ctx, stop)
				if err != nil || event == nil || event.Capture == nil {
					t.Fatalf("Stop preparation = %+v, %v", event, err)
				}
				if event.Capture.Admitted != core.HookCaptureCommitted {
					t.Fatalf("Stop admission = %s", event.Capture.Admitted)
				}
				return *event
			}
			first := prepare()
			if receipt, err := store.CommitCapture(ctx, first); err != nil || receipt.Outcome != core.HookCaptureCommitted {
				t.Fatalf("first Stop = %+v, %v", receipt, err)
			}
			var activity, phase string
			if err := store.db.QueryRowContext(ctx, `SELECT json_extract(driver_state,'$.activity'),json_extract(driver_state,'$.activity.state')
                FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).Scan(&activity, &phase); err != nil ||
				phase != "idle" {
				t.Fatalf("first Stop activity = %q, %v", activity, err)
			}

			stop.ObservedAtMs++
			seedClaudeCaptureInputs(t, store, stop.ProviderSession, stop.ObservedAtMs)
			const answer = "Captured raw chat answer."
			stop.Final = &core.HookFinalText{Text: answer, OriginalBytes: uint64(len(answer))}
			second := prepare()
			if second.Capture.Provisional || !equalOptionalText(second.Capture.Batch, first.Capture.Batch) {
				t.Fatalf("idle Stop did not target the current batch: %+v", second.Capture)
			}
			if peer == "Go" {
				if receipt, err := store.CommitCapture(ctx, second); err != nil || receipt.Outcome != core.HookCaptureCommitted {
					t.Fatalf("idle Stop = %+v, %v", receipt, err)
				}
			} else {
				root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
				queue := testHookOpen(t, root)
				if published, err := queue.Enqueue(ctx, second); err != nil || published.Status != core.HookPublicationQueued {
					t.Fatalf("native Stop enqueue = %+v, %v", published, err)
				}
				if err := queue.Close(); err != nil {
					t.Fatal(err)
				}
				fakeHome := t.TempDir()
				flushCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				// Like the other __flush fixtures, let the worker create its
				// own session. The bounded runner makes it a group leader first.
				cmd := exec.CommandContext(flushCtx, native, "__flush", string(second.ID))
				cmd.Dir = fakeHome
				cmd.Env = []string{"HOME=" + fakeHome, "XDG_CONFIG_HOME=" + filepath.Join(fakeHome, "config"), "TMT_HOME=" + root.Dir}
				var stderr bytes.Buffer
				cmd.Stderr = &stderr
				stdout, err := clitest.Output(cmd)
				if err != nil || string(stdout) != "R" {
					t.Fatalf("native Stop flush stdout=%q stderr=%q: %v", stdout, stderr.String(), err)
				}
			}
			var state, captured, after, pending, receipt string
			var linked bool
			if err := store.db.QueryRowContext(ctx, `SELECT p.state,COALESCE(p.answer_text,''),
                json_extract(s.driver_state,'$.activity'),
                (SELECT state FROM request_passthrough WHERE request_id='pending-input'),
                (SELECT outcome FROM hook_capture_receipts WHERE event_id=?2),
                EXISTS(SELECT 1 FROM capture_entries e JOIN recent_responses f ON f.sequence=e.response_sequence
                       WHERE p.answer_response=f.sequence AND e.batch_id=?3 AND e.kind='final' AND f.text=?4)
                FROM request_passthrough p JOIN identity_session_preferences s ON s.identity_id=?1
                WHERE p.request_id='bound-input'`, bindingOwnerID, second.ID, second.Capture.Batch, answer).
				Scan(&state, &captured, &after, &pending, &receipt, &linked); err != nil ||
				state != "answered" || captured != answer || after != activity || pending != "pending" || receipt != "committed" || !linked {
				t.Fatalf("idle Stop: state=%s answer=%q activity=%s pending=%s receipt=%s linked=%t error=%v",
					state, captured, after, pending, receipt, linked, err)
			}
		})
	}
}

// Native a_late_final_keeps_its_input_batch_and_never_idles_a_new_prompt.
func TestLateClaudeFinalLeavesNewerBoundPassthroughOpen(t *testing.T) {
	parallelStorageFixture(t)
	store, stop := capturePreparationFixture(t)
	ctx := t.Context()
	stop.Turn = nil
	prompt := func(at uint64) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().ObserveDigestPrompt(ports.DigestPromptObservation{
				Expected: stop.Expected, Owner: stop.Owner, Runtime: stop.Runtime,
				ProviderSession: stop.ProviderSession, ObservedAtMs: at,
			})
			requireBindingChange(t, ok, err, true)
			return nil
		})
	}
	prompt(stop.ObservedAtMs - 1)
	event, err := store.PrepareHookCapture(ctx, stop)
	if err != nil || event == nil || event.Capture == nil || event.Capture.Admitted != core.HookCaptureCommitted ||
		event.Capture.Provisional || event.Capture.Batch == nil {
		t.Fatalf("first batch final preparation = %+v, %v", event, err)
	}
	queue := testHookOpen(t, home.Root{Dir: filepath.Dir(store.path), Database: store.path})
	if publication, err := queue.Enqueue(ctx, *event); err != nil || publication.Status != core.HookPublicationQueued {
		t.Fatalf("enqueue older final = %+v, %v", publication, err)
	}
	next := stop.ObservedAtMs + 1
	prompt(next)
	seedClaudeCaptureInputs(t, store, stop.ProviderSession, next)

	snapshot := func() string {
		t.Helper()
		var value string
		if err := store.db.QueryRowContext(ctx, `SELECT json_array(
            (SELECT id FROM capture_batches WHERE identity_id=s.identity_id AND closed_ms IS NULL),
            json_extract(s.driver_state,'$.activity.state'), json_extract(s.driver_state,'$.activity.lastActivityMs'),
            p.state,p.bound_at_ms,p.settled_at_ms,p.answer_response)
            FROM request_passthrough p JOIN identity_session_preferences s ON s.identity_id=?
            WHERE p.request_id='bound-input'`, bindingOwnerID).Scan(&value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	before := snapshot()
	entry, err := queue.NextUncommitted(ctx, nil)
	if err != nil || entry == nil || entry.Event.ID != event.ID {
		t.Fatalf("older queued final = %+v, %v", entry, err)
	}
	if receipt, err := store.CommitCapture(ctx, entry.Event); err != nil || receipt.Outcome != core.HookCaptureCommitted {
		t.Fatalf("late final = %+v, %v", receipt, err)
	}
	if err := queue.MarkCommitted(ctx, entry.Event.ID); err != nil {
		t.Fatal(err)
	}
	if after := snapshot(); after != before {
		t.Fatalf("late final changed the new prompt or passthrough: before=%s after=%s", before, after)
	}
	var retainedBatch string
	if err := store.db.QueryRowContext(ctx, `SELECT e.batch_id FROM capture_entries e JOIN recent_responses f
        ON f.sequence=e.response_sequence WHERE e.kind='final' AND f.text=?`, stop.Final.Text).
		Scan(&retainedBatch); err != nil || retainedBatch != *event.Capture.Batch {
		t.Fatalf("late final batch = %q, %v, want %q", retainedBatch, err, *event.Capture.Batch)
	}
}

func seedClaudeCaptureInputs(t *testing.T, store *Storage, session string, at uint64) {
	t.Helper()
	editResumeFixture(t, store, `INSERT INTO request_attempts
        (attempt_id,request_id,route_kind,recipient_identity_id,originator_kind,originator_identity_id,
         wait_active,status,inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms)
        VALUES ('bound-input','bound-input','inbox',?1,'explicit',?1,0,'sent',0,0,?2,?3,?3),
               ('pending-input','pending-input','inbox',?1,'explicit',?1,0,'sent',0,0,?2,?3,?3)`,
		bindingOwnerID, at, at+60_000)
	editResumeFixture(t, store, `INSERT INTO request_passthrough
        (request_id,delivered_at_ms,state,bound_session,bound_at_ms)
        VALUES ('bound-input',?1,'bound',?2,?1),('pending-input',?1,'pending',NULL,NULL)`, at, session)
}

func BenchmarkPrepareAndCommitHookCapture(b *testing.B) {
	store, input := capturePreparationFixture(b)
	ctx := b.Context()
	if _, err := store.db.ExecContext(ctx, `WITH RECURSIVE fixture(n) AS (
		VALUES (1) UNION ALL SELECT n+1 FROM fixture WHERE n<512)
		INSERT INTO identities (id,name,canonical_name,lifetime,created_at,updated_at)
		SELECT printf('a0be3c52-44c8-44e5-922b-%012d',n),printf('Seat %d',n),
			printf('seat-%d',n),'saved','1000','1000' FROM fixture;
		WITH RECURSIVE fixture(n) AS (VALUES (1) UNION ALL SELECT n+1 FROM fixture WHERE n<1024)
		INSERT INTO capture_batches (id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,
			provider_turn,created_ms,closed_ms)
		SELECT printf('b0be3c52-44c8-44e5-922b-%012d',n),?1,?2,'claude','saved-session',
			120,'runtime-start','fixture-turn',8000,8500 FROM fixture`, bindingOwnerID, bindingID1); err != nil {
		b.Fatal(err)
	}
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	hook, err := OpenExistingCapture(ctx, root, 30*time.Second)
	if err != nil || hook == nil {
		b.Fatalf("existing hook store = %v, %v", hook, err)
	}
	defer hook.Close()
	input.Continuation = true
	for b.Loop() {
		input.ObservedAtMs++
		event, err := hook.PrepareHookCapture(ctx, input)
		if err != nil || event == nil || event.Capture.Admitted != core.HookCaptureCommitted {
			b.Fatalf("prepare = %+v, %v", event, err)
		}
		receipt, err := hook.CommitCapture(ctx, *event)
		if err != nil || receipt.Outcome != core.HookCaptureCommitted {
			b.Fatalf("commit = %+v, %v", receipt, err)
		}
	}
}

func TestClaudePromptAdmitsOrdinaryStopAndKeepsNewerActivity(t *testing.T) {
	parallelStorageFixture(t)
	store, stop := capturePreparationFixture(t)
	ctx := t.Context()
	stop.Turn = nil
	editResumeFixture(t, store, "UPDATE identity_session_preferences SET driver_state=?, driver_state_version=6 WHERE identity_id=?",
		`{"model":"starting-model","noStartupIdle":{"session":"saved-session","pid":120,"start":"runtime-start"}}`, bindingOwnerID)
	prompt := ports.DigestPromptObservation{Expected: stop.Expected, Owner: stop.Owner, Runtime: stop.Runtime,
		ProviderSession: stop.ProviderSession, ObservedAtMs: stop.ObservedAtMs - 3}
	event, err := store.PrepareHookCapture(ctx, stop)
	if err != nil || event == nil || event.Capture.Admitted != core.HookCaptureNoAdmittedStart {
		t.Fatalf("Stop before prompt = %+v, %v", event, err)
	}
	observe := func(p ports.DigestPromptObservation, want bool) {
		t.Helper()
		writeBindingTest(t, store, func(tx ports.StoreTx) error {
			ok, err := tx.Bindings().ObserveDigestPrompt(p)
			requireBindingChange(t, ok, err, want)
			return nil
		})
	}
	observe(prompt, true)
	prompt.ObservedAtMs++
	observe(prompt, true)
	older := prompt
	older.ObservedAtMs--
	observe(older, false)
	var model, phase string
	var turn, suppression *string
	var since, last uint64
	if err := store.db.QueryRowContext(ctx, `SELECT json_extract(driver_state,'$.model'),json_extract(driver_state,'$.activity.state'),
		json_extract(driver_state,'$.activity.turn'),json_extract(driver_state,'$.noStartupIdle'),
		json_extract(driver_state,'$.activity.sinceMs'),json_extract(driver_state,'$.activity.lastActivityMs')
		FROM identity_session_preferences WHERE identity_id=?`, bindingOwnerID).
		Scan(&model, &phase, &turn, &suppression, &since, &last); err != nil || model != "starting-model" ||
		phase != "working" || turn != nil || suppression != nil || since != prompt.ObservedAtMs || last != prompt.ObservedAtMs {
		t.Fatalf("prompt state = %q %q %v %v %d %d, %v", model, phase, turn, suppression, since, last, err)
	}
	event, err = store.PrepareHookCapture(ctx, stop)
	if err != nil || event == nil || event.Capture.Admitted != core.HookCaptureCommitted {
		t.Fatalf("ordinary Stop after prompt = %+v, %v", event, err)
	}
	receipt, err := store.CommitCapture(ctx, *event)
	if err != nil || receipt.Outcome != core.HookCaptureCommitted {
		t.Fatalf("ordinary Stop receipt = %+v, %v", receipt, err)
	}
}

// Native ingest_pending_hook_captures_for_identity_until uses the worker's
// remaining allowance for a contended Core write and restores its own wait.
func TestCommitCaptureWithinRestoresWaitAfterBusy(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	root := testRoot(t)
	writer := testStorageAt(t, root)
	reader, err := OpenExistingCapture(ctx, root, 0)
	if err != nil || reader == nil {
		t.Fatalf("open capture store: %v, %v", reader, err)
	}
	defer reader.Close()
	lock, err := writer.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	event := historicalHookCapture(hookID1, "1f2f8c9c-ecc4-46e5-9230-e08a7bf54f61")
	started := time.Now()
	bounded, cancel := context.WithDeadline(ctx, started.Add(120*time.Millisecond))
	defer cancel()
	if _, err := reader.CommitCaptureWithin(bounded, event); !isBusy(err) && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("scoped capture with writer held = %v", err)
	}
	if elapsed := time.Since(started); elapsed < 75*time.Millisecond {
		t.Fatalf("capture inherited zero wait instead of using its worker budget: %s", elapsed)
	}
	var wait int
	if err := reader.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&wait); err != nil || wait != 0 {
		t.Fatalf("restored wait = %d, %v", wait, err)
	}
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := reader.transact(ctx, true, func(r records) error {
		receipt, err := readHookReceipt(r, event.ID)
		if err != nil || receipt != nil {
			t.Fatalf("busy capture changed receipt: %+v, %v", receipt, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if receipt, err := reader.CommitCapture(ctx, event); err != nil || receipt.EventID != event.ID {
		t.Fatalf("capture after lock release = %+v, %v", receipt, err)
	}
}

// An independent Claude turn end carries the consented usage follow-up and
// its transcript path into the queued event, as native observe_turn's
// CaptureFollowUp does (provider_hook_command.rs:537-541); a learning
// follow-up has no launch to belong to and is still refused.
func TestIndependentClaudeStopCarriesTheUsageFollowUp(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverClaude)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(adoption)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	binding = *resumeFixtureSnapshot(t, store, binding.IdentityID).PriorBinding
	var fingerprint string
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		fingerprint, err = tx.Bindings().ReadCaptureSelectionFingerprint(binding.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	source := "/private/claude/projects/p/session.jsonl"
	p := ports.HookCapturePreparation{Expected: binding, Runtime: adoption.Runtime, Driver: core.DriverClaude,
		ProviderSession: adoption.ProviderSession, CaptureSelectionFingerprint: fingerprint,
		ObservedAtMs: uint64(time.Now().UnixMilli()), FollowUp: core.HookCaptureFollowUp{Usage: true, Transcript: &source}}
	event, err := store.PrepareHookCapture(ctx, p)
	if err != nil || event == nil || !event.FollowUp.Usage || event.FollowUp.Transcript == nil || *event.FollowUp.Transcript != source {
		t.Fatalf("usage follow-up event = %+v (%v)", event, err)
	}
	// No turn was admitted, so the capture itself is not applied; its receipt
	// is still written (no batch) and the usage read finds it by event and
	// identity, whatever the outcome.
	if event.Capture.Admitted != core.HookCaptureNoAdmittedStart {
		t.Fatalf("admission = %q, want a Stop with no admitted turn", event.Capture.Admitted)
	}
	if _, err := store.CommitCapture(ctx, *event); err != nil {
		t.Fatal(err)
	}
	coordinates := *event
	coordinates.FollowUp.Transcript = nil
	if target, err := store.ReadHookUsageTarget(ctx, coordinates); err != nil || target == nil {
		t.Fatalf("usage target after a Stop with no admitted turn = %+v (%v)", target, err)
	}
	plain := p
	plain.FollowUp = core.HookCaptureFollowUp{}
	if event, err := store.PrepareHookCapture(ctx, plain); err != nil || event == nil || event.FollowUp != (core.HookCaptureFollowUp{}) {
		t.Fatalf("event without consent = %+v (%v), want no follow-up", event, err)
	}
	learning := p
	learning.FollowUp.Learning = &core.HookCaptureLearning{}
	if event, err := store.PrepareHookCapture(ctx, learning); err != nil || event != nil {
		t.Fatalf("learning follow-up on an independent capture = %+v (%v), want refused", event, err)
	}
}

// A usage-only Stop (the Codex Stop that named no turn) is native
// CaptureEvent::usage_only (hook_queue/capture.rs:235-246): the capture's
// coordinates with no admission, no response and no provisional batch, and
// the usage follow-up. It is refused with a turn, a final or no usage, and
// for any driver but Codex.
func TestIndependentCodexUsageOnlyStopAdmitsNoCapture(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := bindingFixture(t)
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	adoption := initialSessionTestInput(resumeFixtureSnapshot(t, store, binding.IdentityID), core.DriverCodex)
	writeBindingTest(t, store, func(tx ports.StoreTx) error {
		ok, err := tx.Bindings().AdoptInitialSession(adoption)
		requireBindingChange(t, ok, err, true)
		return nil
	})
	binding = *resumeFixtureSnapshot(t, store, binding.IdentityID).PriorBinding
	var fingerprint string
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		fingerprint, err = tx.Bindings().ReadCaptureSelectionFingerprint(binding.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	source := "/private/codex/sessions/2026/09/29/rollout.jsonl"
	p := ports.HookCapturePreparation{Expected: binding, Runtime: adoption.Runtime, Driver: core.DriverCodex,
		ProviderSession: adoption.ProviderSession, CaptureSelectionFingerprint: fingerprint, UsageOnly: true,
		ObservedAtMs: uint64(time.Now().UnixMilli()), FollowUp: core.HookCaptureFollowUp{Usage: true, Transcript: &source}}
	event, err := store.PrepareHookCapture(ctx, p)
	if err != nil || event == nil {
		t.Fatalf("usage-only event = %+v (%v)", event, err)
	}
	c := event.Capture
	if c.Admitted != core.HookCaptureNotApplicable || c.Response != nil || c.Provisional || c.Batch != nil || c.Turn != nil ||
		!event.FollowUp.Usage || event.FollowUp.Transcript == nil || *event.FollowUp.Transcript != source {
		t.Fatalf("usage-only event = %+v follow-up %+v", c, event.FollowUp)
	}
	receipt, err := store.CommitCapture(ctx, *event)
	if err != nil || receipt.Outcome != core.HookCaptureNotApplicable {
		t.Fatalf("usage-only commit = %+v (%v)", receipt, err)
	}
	coordinates := *event
	coordinates.FollowUp.Transcript = nil
	if target, err := store.ReadHookUsageTarget(ctx, coordinates); err != nil || target == nil || target.WakeEndedAtMs != nil {
		t.Fatalf("usage target of a usage-only Stop = %+v (%v), want one that closes no wake", target, err)
	}
	// The direct path of an unavailable queue has no capture for it.
	if _, err := store.CommitIndependentDirectCapture(ctx, *event, p); err == nil {
		t.Fatal("a usage-only Stop was taken by the direct capture")
	}
	// With a real open batch that names a turn, the event keeps that batch,
	// still captures nothing, and neither the batch nor the activity changes.
	turn := "turn-one"
	const tagged = "b0be3c52-44c8-44e5-922b-000000000001"
	if _, err := store.db.ExecContext(ctx, `INSERT INTO capture_batches
		(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,provider_turn,created_ms,closed_ms)
		VALUES (?,?,?,'codex',?,?,?,?,?,NULL)`, tagged, binding.IdentityID, binding.ID, adoption.ProviderSession,
		adoption.Runtime.PID, adoption.Runtime.StartIdentity, turn, p.ObservedAtMs); err != nil {
		t.Fatal(err)
	}
	state := func() string {
		var batches, document string
		if err := store.db.QueryRowContext(ctx, `SELECT
			(SELECT group_concat(id || ':' || COALESCE(provider_turn,'none') || ':' || COALESCE(closed_ms,'open')) FROM capture_batches),
			COALESCE((SELECT driver_state FROM identity_session_preferences WHERE identity_id=?),'none')`,
			binding.IdentityID).Scan(&batches, &document); err != nil {
			t.Fatal(err)
		}
		return batches + " | " + document
	}
	before := state()
	p.ObservedAtMs++
	kept, err := store.PrepareHookCapture(ctx, p)
	if err != nil || kept == nil || kept.Capture.Batch == nil || *kept.Capture.Batch != tagged || kept.Capture.Provisional ||
		kept.Capture.Admitted != core.HookCaptureNotApplicable {
		t.Fatalf("usage-only event beside a tagged batch = %+v (%v)", kept, err)
	}
	receipt, err = store.CommitCapture(ctx, *kept)
	if err != nil || receipt.Outcome != core.HookCaptureNotApplicable || receipt.BatchID == nil || *receipt.BatchID != tagged {
		t.Fatalf("usage-only commit beside a tagged batch = %+v (%v)", receipt, err)
	}
	coordinates = *kept
	coordinates.FollowUp.Transcript = nil
	if target, err := store.ReadHookUsageTarget(ctx, coordinates); err != nil || target == nil || target.WakeEndedAtMs != nil {
		t.Fatalf("usage target beside a tagged batch = %+v (%v), want one that closes no wake", target, err)
	}
	if after := state(); after != before {
		t.Fatalf("a usage-only Stop changed stored state\nbefore: %s\n after: %s", before, after)
	}
	for name, refused := range map[string]func(*ports.HookCapturePreparation){
		"a turn":   func(p *ports.HookCapturePreparation) { p.Turn = &turn },
		"a final":  func(p *ports.HookCapturePreparation) { p.Final = &core.HookFinalText{Text: "a", OriginalBytes: 1} },
		"no usage": func(p *ports.HookCapturePreparation) { p.FollowUp = core.HookCaptureFollowUp{} },
		"claude":   func(p *ports.HookCapturePreparation) { p.Driver = core.DriverClaude },
	} {
		other := p
		refused(&other)
		if event, err := store.PrepareHookCapture(ctx, other); err != nil || event != nil {
			t.Errorf("usage-only with %s = %+v (%v), want refused", name, event, err)
		}
	}
}

func TestOwnedCodexUsageOnlyStopAdmitsNoCapture(t *testing.T) {
	store, intent, start := codexHookFixture(t)
	ctx := t.Context()
	createCodexHookIntent(t, store, intent)
	observeCodexFixture(t, store, start, true)
	binding := admitCodexFixture(t, store, intent, start.Runtime)
	if binding == nil {
		t.Fatal("Codex launch was not admitted")
	}
	turn := start
	turn.Expected, turn.Kind, turn.Turn, turn.ObservedAtMs = *binding, core.CodexHookTurnStarted, "current-turn", 2850
	observeCodexFixture(t, store, turn, true)
	var batch string
	if err := store.db.QueryRowContext(ctx, `SELECT id FROM capture_batches
		WHERE identity_id=? AND binding_id=? AND provider_turn=? AND closed_ms IS NULL`,
		binding.IdentityID, binding.ID, turn.Turn).Scan(&batch); err != nil {
		t.Fatalf("read admitted turn batch: %v", err)
	}
	before := resumeFixtureSnapshot(t, store, binding.IdentityID)
	transcript := "/private/codex/sessions/rollout.jsonl"
	stop := ports.HookCapturePreparation{
		Expected: *before.PriorBinding, Owner: start.Owner, Runtime: start.Runtime, Driver: core.DriverCodex,
		ProviderSession: start.Session, ObservedAtMs: 2900, UsageOnly: true,
		FollowUp: core.HookCaptureFollowUp{Usage: true, Transcript: &transcript},
	}
	event, err := store.PrepareHookCapture(ctx, stop)
	if err != nil || event == nil || event.Capture == nil {
		t.Fatalf("prepared owned usage-only event = %+v (%v)", event, err)
	}
	c := event.Capture
	if c.Admitted != core.HookCaptureNotApplicable || c.Response != nil || c.Provisional || c.Turn != nil ||
		c.Batch == nil || *c.Batch != batch || !reflect.DeepEqual(event.FollowUp, stop.FollowUp) {
		t.Fatalf("owned usage-only capture = %+v, follow-up = %+v", c, event.FollowUp)
	}
	receipt, err := store.CommitCapture(ctx, *event)
	if err != nil || receipt.Outcome != core.HookCaptureNotApplicable || receipt.BatchID == nil || *receipt.BatchID != batch {
		t.Fatalf("owned usage-only receipt = %+v (%v)", receipt, err)
	}
	coordinates := *event
	coordinates.FollowUp.Transcript = nil
	if target, err := store.ReadHookUsageTarget(ctx, coordinates); err != nil || target == nil || target.WakeEndedAtMs != nil {
		t.Fatalf("owned usage-only target = %+v (%v), want telemetry without a wake close", target, err)
	}
	if after := resumeFixtureSnapshot(t, store, binding.IdentityID); !reflect.DeepEqual(before, after) {
		t.Fatalf("usage-only Stop changed the running binding or preferences")
	}
	var open, total, finals int
	if err := store.db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM capture_batches WHERE id=? AND provider_turn=? AND closed_ms IS NULL),
		(SELECT count(*) FROM capture_batches), (SELECT count(*) FROM recent_responses)`,
		batch, turn.Turn).Scan(&open, &total, &finals); err != nil || open != 1 || total != 1 || finals != 0 {
		t.Fatalf("batch/response state = open %d, total %d, finals %d (%v)", open, total, finals, err)
	}

	for _, row := range []struct {
		name   string
		change func(*ports.HookCapturePreparation)
	}{
		{"stale owner", func(p *ports.HookCapturePreparation) { p.Owner.StartIdentity = "reused-owner" }},
		{"stale runtime", func(p *ports.HookCapturePreparation) { p.Runtime.StartIdentity = "reused-runtime" }},
		{"other session", func(p *ports.HookCapturePreparation) { p.ProviderSession = "other-session" }},
		{"interrupt", func(p *ports.HookCapturePreparation) { p.Interrupted = true }},
		{"turn", func(p *ports.HookCapturePreparation) { p.Turn = &turn.Turn }},
		{"final", func(p *ports.HookCapturePreparation) {
			p.Final = &core.HookFinalText{Text: "ignored", OriginalBytes: 7}
		}},
		{"no usage", func(p *ports.HookCapturePreparation) { p.FollowUp = core.HookCaptureFollowUp{} }},
	} {
		t.Run(row.name, func(t *testing.T) {
			other := stop
			row.change(&other)
			if event, err := store.PrepareHookCapture(ctx, other); err != nil || event != nil {
				t.Fatalf("prepared refused usage-only Stop = %+v (%v)", event, err)
			}
		})
	}
}
