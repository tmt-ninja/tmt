package storage

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
)

// Native context.rs contracts: exact endpoint, per-item and bulk attention,
// strict retention, and the native 500-scalar role bound.
func TestReadCallerContextUsesExactEndpointAndNativeAttentionCounts(t *testing.T) {
	parallelStorageFixture(t)
	store := bindingFixture(t)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	ctx := t.Context()
	caller := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	other := reservationFixture(bindingID2, bindingOtherID, "%1")
	other.Target.Server.ID = "other-server"
	other.Target.Server.Socket = "/tmp/private-other-context"
	publishBindingFixture(t, store, other)

	role := strings.Repeat("😺", 500)
	editResumeFixture(t, store, "INSERT INTO role_profiles(identity_id,content,updated_at) VALUES(?,?, '2000-01-01T00:00:00Z')",
		bindingOwnerID, role+"!")
	const cutoff = 10000
	for i, tc := range []struct {
		status          string
		sender, target  core.IdentityID
		revision, ack   uint64
		recipient, seen uint64
		expires         uint64
	}{
		{"queued", bindingOwnerID, bindingOtherID, 11, 0, 0, 0, cutoff + 1},
		{"sent", bindingOwnerID, bindingOtherID, 3, 0, 0, 0, cutoff + 1},
		{"queued", bindingOwnerID, bindingOtherID, 12, 12, 0, 0, cutoff + 1},
		{"queued", bindingOwnerID, bindingOtherID, 13, 0, 0, 0, cutoff},
		{"queued", bindingOtherID, bindingOwnerID, 0, 0, 11, 0, cutoff + 1},
		{"queued", bindingOtherID, bindingOwnerID, 0, 0, 3, 0, cutoff + 1},
		{"queued", bindingOtherID, bindingOwnerID, 0, 0, 12, 12, cutoff + 1},
		{"sent", bindingOtherID, bindingOwnerID, 0, 0, 12, 0, cutoff + 1},
		{"queued", bindingOtherID, bindingOwnerID, 0, 0, 13, 0, cutoff},
	} {
		editResumeFixture(t, store, `INSERT INTO request_attempts(attempt_id,request_id,route_kind,wait_active,status,
			inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,originator_kind,
			originator_identity_id,recipient_identity_id,attention_revision,attention_acknowledged_revision,
			recipient_attention_revision,recipient_attention_acknowledged_revision,message_text)
			VALUES(?,?,'inbox',0,?,0,0,100,200,?,'verified',?,?,?,?,?,?,'private fixture body')`,
			fmt.Sprintf("context-attempt-%d", i), fmt.Sprintf("context-request-%d", i), tc.status, tc.expires,
			tc.sender, tc.target, tc.revision, tc.ack, tc.recipient, tc.seen)
	}
	editResumeFixture(t, store, `INSERT INTO request_attempts(attempt_id,request_id,route_kind,wait_active,status,
		inject_preamble,cadence_reserved,prepared_at_ms,expires_at_ms,retention_expires_at_ms,
		server_id,socket_path,server_pid,server_start_time,pane_id,pane_pid,recipient_identity_id,recipient_attention_revision)
		VALUES('context-pane-attempt','context-pane-request','pane',0,'queued',0,0,100,200,10001,
			'fixture','/tmp/private-caller-context-pane',1,'fixture','%1',2,?,20)`, bindingOwnerID)

	check := func(expect uint64) {
		t.Helper()
		before := roomFixtureCursor(t, store)
		bytesBefore := contextTestBytes(t, root.Database)
		walBefore := contextTestBytes(t, root.Database+"-wal")
		snapshot, err := ReadCallerContext(ctx, root, caller.EndpointKey(), cutoff)
		if err != nil || snapshot == nil || snapshot.Identity.ID != bindingOwnerID || snapshot.Binding.ID != caller.ID ||
			snapshot.Role == nil || *snapshot.Role != role || !snapshot.RoleTruncated ||
			snapshot.Originated != expect || snapshot.Incoming != expect {
			t.Fatalf("caller context = %+v, %v", snapshot, err)
		}
		if !bytes.Equal(bytesBefore, contextTestBytes(t, root.Database)) ||
			!bytes.Equal(walBefore, contextTestBytes(t, root.Database+"-wal")) ||
			roomFixtureCursor(t, store) != before {
			t.Fatal("caller context changed retained database bytes or cursor")
		}
	}
	check(2)
	editResumeFixture(t, store, `INSERT INTO request_attention_identities(identity_id,latest_revision,acknowledged_through)
		VALUES(?1,13,4);
		INSERT INTO request_recipient_attention_identities(identity_id,latest_revision,acknowledged_through)
		VALUES(?1,20,4)`, bindingOwnerID)
	check(1)

	for _, endpoint := range []core.EndpointKey{
		{Host: caller.Server.Host, ServerID: "missing-server", PaneID: "%1"},
		{Host: "different-host", ServerID: caller.Server.ID, PaneID: "%1"},
		{Host: caller.Server.Host, ServerID: caller.Server.ID, PaneID: "%99"},
	} {
		if snapshot, err := ReadCallerContext(ctx, root, endpoint, cutoff); err != nil || snapshot != nil {
			t.Fatalf("foreign endpoint %+v = %+v, %v", endpoint, snapshot, err)
		}
	}
	snapshot, err := ReadCallerContext(ctx, root, other.Target.EndpointKey(), cutoff)
	if err != nil || snapshot == nil || snapshot.Identity.ID != bindingOtherID || snapshot.Role != nil || snapshot.RoleTruncated {
		t.Fatalf("same-number pane on its own server = %+v, %v", snapshot, err)
	}
	editResumeFixture(t, store, "UPDATE identities SET retired_at_ms=? WHERE id=?", cutoff, bindingOwnerID)
	if snapshot, err := ReadCallerContext(ctx, root, caller.EndpointKey(), cutoff); err != nil || snapshot != nil {
		t.Fatalf("retired endpoint = %+v, %v", snapshot, err)
	}
}

func TestReadAgyPromptContextSkipsSampledAccount(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := bindingFixture(t)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	seedResumeFixture(t, store)

	const state = `{"consumption":{"value":{"inputTokens":3,"outputTokens":2,"cachedInputTokens":1,
		"epoch":"a0be3c52-44c8-44e5-922b-44a0201a9715","sequence":1,"observedAtMs":6000,"complete":true,"gap":false,
		"rateLimits":{"provider":"agy","observedAtMs":5500,"windows":[{"windowMinutes":10080,"usedPercent":40,"resetsAtMs":9000000}]}}}}`
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET preferred_harness='agy', remembered_harness='agy',
		runtime_mode='default',driver_state_version=4,driver_state=json(?) WHERE identity_id=?`, state, bindingOwnerID)
	editResumeFixture(t, store, `INSERT INTO role_profiles(identity_id,content,updated_at)
		VALUES(?,'Reviewer','2000-01-01T00:00:00Z')`, bindingOwnerID)
	readDisplay := func() (*core.RuntimeDisplay, error) {
		var display *core.RuntimeDisplay
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			display, err = tx.Bindings().ReadRuntimeDisplay(bindingOwnerID)
			return err
		})
		return display, err
	}
	if got, err := readDisplay(); err != nil || got == nil || got.Consumption == nil || got.Consumption.RateLimits == nil {
		t.Fatalf("fixture did not load sampled usage limits: %+v, %v", got, err)
	}
	editResumeFixture(t, store, "ALTER TABLE consumption_sources RENAME COLUMN latest TO hidden_latest")
	if got, err := readDisplay(); got != nil || err == nil || !strings.Contains(err.Error(), "no such column: latest") {
		t.Fatalf("fixture did not block the sampled account query: %+v, %v", got, err)
	}

	before := roomFixtureCursor(t, store)
	snapshot, remembered, err := ReadAgyPromptContext(ctx, root, binding.EndpointKey(), 10000)
	if err != nil || snapshot == nil || snapshot.Binding.ID != binding.ID || snapshot.Role == nil || *snapshot.Role != "Reviewer" ||
		remembered == nil || remembered.Driver != core.DriverAgy || remembered.Mode != core.ResumeRuntimeDefault ||
		remembered.ProviderSession != savedResumeSession {
		t.Fatalf("Agy caller context = %+v, remembered %+v, error %v", snapshot, remembered, err)
	}
	if after := roomFixtureCursor(t, store); after != before {
		t.Fatalf("caller context advanced the cursor: %v -> %v", before, after)
	}
}

func TestReadCallerContextDoesNotProvisionAnAbsentStore(t *testing.T) {
	parallelStorageFixture(t)
	root := testRoot(t)
	endpoint := core.EndpointKey{Host: "tmux", ServerID: "server", PaneID: "%1"}
	if snapshot, err := ReadCallerContext(t.Context(), root, endpoint, 10000); err != nil || snapshot != nil {
		t.Fatalf("absent store context = %+v, %v", snapshot, err)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("caller context provisioned a data root: %v", err)
	}
}

func TestStorageReadAgyPromptContextReusesStoreWait(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	store := bindingFixture(t)
	root := home.Root{Dir: filepath.Dir(store.path), Database: store.path}
	binding := publishBindingFixture(t, store, reservationFixture(bindingID1, bindingOwnerID, "%1"))
	seedResumeFixture(t, store)
	editResumeFixture(t, store, `UPDATE identity_session_preferences SET preferred_harness='agy', remembered_harness='agy',
		runtime_mode='default',provider_session_id=? WHERE identity_id=?`, savedResumeSession, bindingOwnerID)
	// Close the fixture handle and confirm the standalone 100 ms reader fails
	// when another connection holds an exclusive WAL lock, while the capture
	// store's own ReadAgyPromptContext waits up to its 500 ms allowance.
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	dsn, err := sqliteopen.ConfigureDSN(url.URL{Scheme: "file", Path: root.Database}, sqliteopen.Options{})
	if err != nil {
		t.Fatal(err)
	}
	locker, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	locker.SetMaxOpenConns(1)
	defer locker.Close()
	conn, err := locker.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE; UPDATE change_cursor SET value=value WHERE id=1; COMMIT"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReadAgyPromptContext(ctx, root, binding.EndpointKey(), 10000); err == nil {
		t.Fatal("standalone ReadAgyPromptContext succeeded while exclusive lock was held")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := locker.Close(); err != nil {
		t.Fatal(err)
	}
	locker, err = sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	locker.SetMaxOpenConns(1)
	defer locker.Close()
	conn, err = locker.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Use rollback journal so BEGIN EXCLUSIVE blocks an already open store's
	// reader between transactions until the writer releases after 200 ms.
	if _, err := conn.ExecContext(ctx, "PRAGMA journal_mode=DELETE"); err != nil {
		t.Fatal(err)
	}
	opened, err := OpenExistingCapture(ctx, root, 500*time.Millisecond)
	if err != nil || opened == nil {
		t.Fatalf("open capture store: %v", err)
	}
	defer opened.Close()
	if _, err := conn.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	time.AfterFunc(200*time.Millisecond, func() {
		_, err := conn.ExecContext(context.Background(), "ROLLBACK")
		done <- err
	})
	snapshot, remembered, err := opened.ReadAgyPromptContext(ctx, binding.EndpointKey(), 10000)
	if rollbackErr := <-done; rollbackErr != nil {
		t.Fatal(rollbackErr)
	}
	if err != nil || snapshot == nil || snapshot.Binding.ID != binding.ID || remembered == nil || remembered.Driver != core.DriverAgy {
		t.Fatalf("store.ReadAgyPromptContext under 200 ms exclusive lock = %+v, %+v, %v", snapshot, remembered, err)
	}
}

func contextTestBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
