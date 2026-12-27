package colabstore

import (
	"os"
	"path/filepath"
	"testing"
)

const withoutPageViews = `DROP TRIGGER page_views_receipt; DROP TRIGGER page_views_checkpoint;
	DROP TRIGGER page_views_epoch; DROP TRIGGER page_views_deletion; DROP TABLE page_views;`

// The table for page views arrives without a schema step. So a space of the
// release before it opens for stopped commands right after an upgrade, and that
// release still opens the space afterwards.
func TestPageViewsTakeNoSchemaStep(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "colab", databaseName)
	openAndClose(t, root)
	editDatabase(t, path, withoutPageViews)
	objects := func() (n int) {
		t.Helper()
		db, err := openColabSQLite(path, false)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE sql IS NOT NULL AND name GLOB 'page_views*'").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	version := func() (n int) {
		t.Helper()
		db, err := openColabSQLite(path, false)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := storeBytes(t, path)
	s, err := Read(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RequireCurrentSchema(t.Context()); err != nil {
		t.Errorf("a stopped command refuses the space: %v", err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if string(storeBytes(t, path)) != string(before) {
		t.Error("a stopped read changed the space")
	}
	for range 2 {
		openAndClose(t, root)
		// 30 is the schema of the release before page views.
		if objects() != 5 || version() != 30 {
			t.Fatalf("%d of the table and its 4 triggers at schema %d", objects(), version())
		}
	}
	if backups, err := filepath.Glob(path + ".pre-*"); err != nil || len(backups) != 0 {
		t.Errorf("a backup without a migration: %v %v", backups, err)
	}

	// Without its triggers the table could keep text its page dropped.
	editDatabase(t, path, withoutPageViews+"CREATE TABLE blocker(x); CREATE INDEX page_views_epoch ON blocker(x);")
	var warned error
	s, err = Open(t.Context(), root, func(err error) { warned = err })
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if warned != nil && objects() != 1 { // the index alone
		t.Errorf("%d objects left of an incomplete table", objects())
	}
	if _, err = os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
