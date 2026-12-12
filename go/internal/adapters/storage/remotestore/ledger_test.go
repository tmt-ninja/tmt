package remotestore

import (
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

const legacyMachineID = "01234567-89ab-4def-8123-456789abcdef"
const legacyRoutePrefix = "/r/0123456789abcdef0123456789abcdef"

func TestMigratesLegacyRemoteMachineAndMembers(t *testing.T) {
	db := openLedgerFixture(t, 5)
	execLedgerFixture(t, db, "INSERT INTO machine VALUES (1, ?1, ?2)", legacyMachineID, legacyRoutePrefix)
	execLedgerFixture(t, db, `INSERT INTO grants VALUES
		('active',zeroblob(32),'browser','http://127.0.0.1:8001','Same name','all','talk','direct',10,NULL,1,0),
		('retired',zeroblob(32),'browser','http://127.0.0.1:8001','Same name','all','status.read','direct',20,NULL,2,1)`)
	for index := 5; index < 8; index++ {
		if err := applyMigration(t.Context(), db, index); err != nil {
			t.Fatal(err)
		}
	}
	execLedgerFixture(t, db, "INSERT INTO settings_designation VALUES (1, ?1, 'active', zeroblob(32))", legacyMachineID)
	if err := migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}

	var id, prefix string
	if err := db.QueryRowContext(t.Context(), "SELECT machine_id, route_prefix FROM machine").Scan(&id, &prefix); err != nil {
		t.Fatal(err)
	}
	if id != legacyMachineID || prefix == legacyRoutePrefix || !routePrefixShape(prefix) {
		t.Fatalf("migrated machine = %q %q", id, prefix)
	}
	for _, want := range []struct {
		client, role string
		send         bool
		rev          int64
		created      int64
		revoked      sql.NullInt64
	}{
		{client: "active", role: "owner", send: true, rev: 2, created: 10},
		{client: "retired", role: "user", rev: 1, created: 20, revoked: sql.NullInt64{Int64: 20, Valid: true}},
	} {
		var role, name string
		var send bool
		var rev, created, associated int64
		var revoked sql.NullInt64
		err := db.QueryRowContext(t.Context(), `SELECT m.role,m.display_name,m.sending_enabled,m.revision,
			m.created_at_ms,m.revoked_at_ms,mm.associated_at_ms
			FROM members m JOIN member_machines mm ON m.remote_id=mm.remote_id AND m.member_id=mm.member_id
			WHERE m.remote_id=?1 AND m.member_id=?2 AND mm.client_id=?2`, id, want.client).
			Scan(&role, &name, &send, &rev, &created, &revoked, &associated)
		if err != nil {
			t.Fatal(err)
		}
		if role != want.role || name != "Same name" || send != want.send || rev != want.rev ||
			created != want.created || revoked != want.revoked || associated != want.created {
			t.Fatalf("%s member = (%q,%q,%t,%d,%d,%v,%d), want %+v", want.client,
				role, name, send, rev, created, revoked, associated, want)
		}
	}
	if count, err := migrationCount(t.Context(), db); err != nil || count != len(remoteMigrations) {
		t.Fatalf("migration ledger = %d, %v", count, err)
	}
	if err := migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	var reopened string
	if err := db.QueryRowContext(t.Context(), "SELECT route_prefix FROM machine").Scan(&reopened); err != nil || reopened != prefix {
		t.Fatalf("second migration changed the route: %q %v", reopened, err)
	}
}

func TestRefusesLegacyRemoteMigrationWithoutRecordingIt(t *testing.T) {
	t.Run("invalid route", func(t *testing.T) {
		db := openLedgerFixture(t, 5)
		execLedgerFixture(t, db, "INSERT INTO machine VALUES (1, ?1, '/r/not-a-legacy-route')", legacyMachineID)
		if err := migrate(t.Context(), db); !errors.Is(err, errLegacyMachine) {
			t.Fatalf("legacy route migration = %v", err)
		}
		if count, err := migrationCount(t.Context(), db); count != 5 || err != nil {
			t.Fatalf("migration ledger = %d, %v", count, err)
		}
	})
	t.Run("invalid member time", func(t *testing.T) {
		db := openLedgerFixture(t, 13)
		execLedgerFixture(t, db, `INSERT INTO grants VALUES
			('legacy',zeroblob(32),'browser','http://127.0.0.1:8001','Legacy','all','talk','direct',-1,NULL,1,0)`)
		if err := migrate(t.Context(), db); !errors.Is(err, errMemberTime) {
			t.Fatalf("member migration = %v", err)
		}
		if count, err := migrationCount(t.Context(), db); count != 13 || err != nil {
			t.Fatalf("migration ledger = %d, %v", count, err)
		}
		for _, table := range []string{"members", "member_machines"} {
			var exists bool
			if err := db.QueryRowContext(t.Context(), "SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE name=?1)", table).Scan(&exists); err != nil || exists {
				t.Fatalf("failed migration left table %s: %t %v", table, exists, err)
			}
		}
	})
}

func TestRemoteMigrationHistoryRejectsMismatchedAndNewerLedgers(t *testing.T) {
	t.Run("mismatched name", func(t *testing.T) {
		db := openLedgerFixture(t, 1)
		execLedgerFixture(t, db, "UPDATE _migrations SET name='foreign' WHERE version=1")
		if err := migrate(t.Context(), db); !errors.Is(err, errLedgerOrder) {
			t.Fatalf("mismatched ledger = %v", err)
		}
	})
	t.Run("future version", func(t *testing.T) {
		db := openLedgerFixture(t, len(remoteMigrations))
		execLedgerFixture(t, db, "INSERT INTO _migrations VALUES (?1, 'future', '')", len(remoteMigrations)+1)
		if err := migrate(t.Context(), db); !errors.Is(err, errNewerLedger) {
			t.Fatalf("newer ledger = %v", err)
		}
	})
}

func openLedgerFixture(t *testing.T, count int) *sql.DB {
	t.Helper()
	path := url.URL{Scheme: "file", Path: filepath.Join(t.TempDir(), "remote.db"),
		RawQuery: "_txlock=immediate&_pragma=foreign_keys(ON)"}
	db, err := sql.Open("sqlite", path.String())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	execLedgerFixture(t, db, migrationLedgerDDL)
	for index := 0; index < count; index++ {
		if err := applyMigration(t.Context(), db, index); err != nil {
			t.Fatalf("prepare migration %d: %v", index+1, err)
		}
	}
	return db
}

func execLedgerFixture(t *testing.T, db *sql.DB, query string, values ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, values...); err != nil {
		t.Fatal(err)
	}
}
