package storagetest

import (
	"database/sql"
	"testing"
)

// KnowStartOptions records for every remembered conversation that its tool was
// started without options, as a start by this release does. Without the record
// a resume of a member that a test wrote by hand asks first.
func KnowStartOptions(t testing.TB, db *sql.DB) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO identity_start_options (identity_id, driver, options)
		SELECT identity_id, remembered_harness, '{}' FROM identity_session_preferences WHERE remembered_harness IS NOT NULL
		UNION SELECT identity_id, harness, '{}' FROM identity_resume_records
		ON CONFLICT (identity_id, driver) DO NOTHING`); err != nil {
		t.Fatal(err)
	}
}
