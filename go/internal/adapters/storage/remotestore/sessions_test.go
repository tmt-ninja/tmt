package remotestore

import (
	"database/sql"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func remoteCode(err error) string {
	var coded *remoteprotocol.Error
	if errors.As(err, &coded) {
		return coded.Code
	}
	return ""
}

// Native tests/admission.rs session_counters_survive_reopen_and_exhaustion_never_wraps.
func TestSessionCountersSurviveReopenAndExhaustionNeverWraps(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	grant, _ := fixtureBrowserGrant()
	session, window := remoteprotocol.NewID(), remoteprotocol.NewID()
	now := uint64(time.Now().UnixMilli())
	open := func() *Store {
		store, err := OpenServing(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	if _, err := store.CommitGrant(ctx, grant, pairingOffer, [32]byte{}); err != nil {
		t.Fatal(err)
	}
	if err := store.StartSession(ctx, grant, session, window, now); err != nil {
		t.Fatal(err)
	}
	consume := func(sequence uint64) error {
		return store.ConsumeSequence(ctx, grant.ClientID, session, window, sequence, now)
	}
	response := func() (uint64, error) { return store.ResponseSequence(ctx, grant.ClientID, session, window) }
	if err := consume(1); err != nil {
		t.Fatal(err)
	}
	if sequence, err := response(); sequence != 2 || err != nil {
		t.Fatalf("first response = %d, %v", sequence, err)
	}
	store.Close()

	store = open()
	if code := remoteCode(consume(1)); code != "REMOTE_REPLAY" {
		t.Fatalf("replayed sequence after reopen = %q", code)
	}
	if err := consume(2); err != nil {
		t.Fatal(err)
	}
	if sequence, err := response(); sequence != 3 || err != nil {
		t.Fatalf("response after reopen = %d, %v", sequence, err)
	}
	if code := remoteCode(consume(math.MaxUint64)); code != "REMOTE_REPLAY" {
		t.Fatalf("skipped sequence = %q", code)
	}
	if err := consume(3); err != nil {
		t.Fatal(err)
	}
	store.Close()

	// Test-only state preparation reaches the uint64 boundary; the store stays
	// the only product opener and this oracle closes before the reopen.
	oracle, err := sql.Open("sqlite", "file:"+filepath.Join(root, "remote", storeLeaf))
	if err != nil {
		t.Fatal(err)
	}
	last := strconv.FormatUint(math.MaxUint64, 10)
	if _, err := oracle.Exec("UPDATE sessions SET next_client_sequence=?1,next_server_sequence=?1", last); err != nil {
		t.Fatal(err)
	}
	oracle.Close()
	store = open()
	defer store.Close()
	if err := consume(math.MaxUint64); err != nil {
		t.Fatal(err)
	}
	for _, sequence := range []uint64{math.MaxUint64, 1} {
		if code := remoteCode(consume(sequence)); code != "REMOTE_REPLAY" {
			t.Fatalf("sequence %d after exhaustion = %q", sequence, code)
		}
	}
	if sequence, err := response(); sequence != math.MaxUint64 || err != nil {
		t.Fatalf("last response = %d, %v", sequence, err)
	}
	if _, err := response(); remoteCode(err) != "REMOTE_CLOSED" {
		t.Fatalf("exhausted response = %v", err)
	}
}

// Sequence and response counters refuse an ended or unknown session and a
// changed grant revision without spending anything.
func TestSequenceAdmissionNeedsTheLiveSessionAndRevision(t *testing.T) {
	ctx := t.Context()
	store, err := OpenServing(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	grant, _ := fixtureBrowserGrant()
	if _, err := store.CommitGrant(ctx, grant, pairingOffer, [32]byte{}); err != nil {
		t.Fatal(err)
	}
	now := uint64(time.Now().UnixMilli())
	session, window := remoteprotocol.NewID(), remoteprotocol.NewID()
	stale := grant
	stale.Revision = 2
	if code := remoteCode(store.StartSession(ctx, stale, session, window, now)); code != "REMOTE_CLOSED" {
		t.Fatalf("start under another revision = %q", code)
	}
	if err := store.StartSession(ctx, grant, session, window, now); err != nil {
		t.Fatal(err)
	}
	if code := remoteCode(store.ConsumeSequence(ctx, grant.ClientID, session, remoteprotocol.NewID(), 1, now)); code != "REMOTE_CLOSED" {
		t.Fatalf("sequence on another window = %q", code)
	}
	limit := 2
	if err := store.EndSession(ctx, grant.ClientID, session, "REMOTE_SESSION_EVICTED", &limit, now); err != nil {
		t.Fatal(err)
	}
	if code := remoteCode(store.ConsumeSequence(ctx, grant.ClientID, session, window, 1, now)); code != "REMOTE_CLOSED" {
		t.Fatalf("sequence after end = %q", code)
	}
	code, recorded, ended, err := store.EndedReason(ctx, grant.ClientID, session, window)
	if err != nil || !ended || code != "REMOTE_SESSION_EVICTED" || recorded == nil || *recorded != 2 {
		t.Fatalf("end reason = %q %v %t %v", code, recorded, ended, err)
	}
	// A second end keeps the first reason.
	if err := store.EndSession(ctx, grant.ClientID, session, "REMOTE_CLOSED", nil, now); err != nil {
		t.Fatal(err)
	}
	if code, _, _, _ := store.EndedReason(ctx, grant.ClientID, session, window); code != "REMOTE_SESSION_EVICTED" {
		t.Fatalf("end reason after second end = %q", code)
	}
	// End notices outlive cleanup only briefly; rows of other windows go at once.
	other := remoteprotocol.NewID()
	if err := store.StartSession(ctx, grant, other, remoteprotocol.NewID(), now); err != nil {
		t.Fatal(err)
	}
	if err := store.PruneSessions(ctx, window, now); err != nil {
		t.Fatal(err)
	}
	if _, _, ended, _ := store.EndedReason(ctx, grant.ClientID, session, window); !ended {
		t.Fatal("a fresh end notice was pruned")
	}
	var rows int
	if err := store.db.QueryRow("SELECT COUNT(*) FROM sessions").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("sessions after pruning another window = %d, %v", rows, err)
	}
	if err := store.PruneSessions(ctx, window, now+uint64(sessionEndNotice.Milliseconds())); err != nil {
		t.Fatal(err)
	}
	if _, _, ended, _ := store.EndedReason(ctx, grant.ClientID, session, window); ended {
		t.Fatal("an end notice outlived its retention")
	}
}

// Native budgets.rs: a fixed minute window per subject, never reset by a
// clock rollback.
func TestCallBudgetIsAFixedMinuteWindowThatRollbackNeverResets(t *testing.T) {
	ctx := t.Context()
	store, err := OpenServing(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	client := remoteprotocol.NewID()
	start := uint64(10 * budgetWindow)
	for range callBudget {
		if err := store.ChargeCall(ctx, client, start); err != nil {
			t.Fatal(err)
		}
	}
	for _, at := range []uint64{start, start + budgetWindow - 1, start - budgetWindow} {
		if code := remoteCode(store.ChargeCall(ctx, client, at)); code != "REMOTE_RATE_LIMITED" {
			t.Fatalf("charge at %d = %q", at, code)
		}
	}
	if err := store.ChargeCall(ctx, remoteprotocol.NewID(), start); err != nil {
		t.Fatalf("another device shares the budget: %v", err)
	}
	if err := store.ChargeCall(ctx, client, start+budgetWindow); err != nil {
		t.Fatalf("the next window did not open: %v", err)
	}
	if code := remoteCode(store.ChargeApproval(ctx, "not-a-uuid", start)); code != "REMOTE_STATE_UNAVAILABLE" {
		t.Fatalf("approval for an invalid recipient = %q", code)
	}
}

// Native settings.rs absent_or_unreadable_session_setting_is_unlimited.
func TestAbsentOrUnreadableSessionSettingIsUnlimited(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	if limit := ReadSettingsOrDefault(root).SessionsPerDevice(); limit != nil {
		t.Fatalf("absent root limit = %d", *limit)
	}
	if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reading settings created state: %v", err)
	}
	if _, err := SetOpen(root, true); err != nil {
		t.Fatal(err)
	}
	if limit := ReadSettingsOrDefault(root).SessionsPerDevice(); limit != nil {
		t.Fatalf("unset limit = %d", *limit)
	}
	if err := os.WriteFile(filepath.Join(root, "remote", settingsLeaf), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	loaded := ReadSettingsOrDefault(root)
	if !loaded.Malformed || loaded.SessionsPerDevice() != nil {
		t.Fatalf("damaged settings = %+v", loaded)
	}
}

// Native settings.rs a_missing_key_is_the_default_and_unknown_keys_are_ignored
// and anything_else_is_malformed_and_reads_as_the_default.
func TestSettingsKeysDefaultsAndMalformedValues(t *testing.T) {
	if parsed := parseSettings([]byte(`{"future":1}`)); !parsed.Open() || parsed.Source() != "default" || parsed.Malformed {
		t.Fatalf("unknown key = %+v", parsed)
	}
	if off := parseSettings([]byte(`{"open":false,"future":[1]}`)); off.Open() || off.Source() != settingsLeaf || off.Malformed {
		t.Fatalf("open off = %+v", off)
	}
	for _, bad := range []string{"", "not json", "[]", `{"open":"yes"}`, `{"open":1}`, `{"sessionsPerDevice":0}`,
		`{"sessionsPerDevice":-1}`, `{"sessionsPerDevice":2.0}`, `{"sessionsPerDevice":"2"}`, `{} {}`} {
		if parsed := parseSettings([]byte(bad)); !parsed.Malformed || !parsed.Open() {
			t.Errorf("%q = %+v; want malformed defaults", bad, parsed)
		}
	}
	explicit := parseSettings([]byte(`{"sessionsPerDevice":null}`))
	if explicit.Malformed || explicit.SessionsPerDevice() != nil || explicit.SessionsSource() != settingsLeaf {
		t.Fatalf("explicit off = %+v", explicit)
	}
	if two := parseSettings([]byte(`{"sessionsPerDevice":2}`)).SessionsPerDevice(); two == nil || *two != 2 {
		t.Fatalf("limit two = %v", two)
	}
}

// A setter keeps the other members and their order, and refuses a zero cap.
func TestSessionLimitSetterPreservesOtherSettings(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "remote"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "remote", settingsLeaf)
	if err := os.WriteFile(path, []byte(`{"future":[1,2],"open":false}`), 0600); err != nil {
		t.Fatal(err)
	}
	two := 2
	if _, err := SetSessionsPerDevice(root, &two); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != `{"future":[1,2],"open":false,"sessionsPerDevice":2}` {
		t.Fatalf("settings after set = %s", data)
	}
	if _, err := SetSessionsPerDevice(root, nil); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != `{"future":[1,2],"open":false,"sessionsPerDevice":null}` {
		t.Fatalf("settings after off = %s", data)
	}
	zero := 0
	if _, err := SetSessionsPerDevice(root, &zero); remoteCode(err) != "REMOTE_INPUT_INVALID" {
		t.Fatalf("zero limit = %v", err)
	}
}
