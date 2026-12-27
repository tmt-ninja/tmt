package colabstore

import (
	"path/filepath"
	"testing"
)

// The table arrives without a schema step. A space of the release before it is
// read without one, and that release still opens the space afterwards.
func TestAgentPagesTakeNoSchemaStep(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "colab", databaseName)
	openAndClose(t, root)
	editDatabase(t, path, "DROP TABLE agent_pages")
	before := storeBytes(t, path)
	const page = "00000000-0000-4000-8000-000000000071"
	s, err := Read(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RequireCurrentSchema(t.Context()); err != nil {
		t.Errorf("a stopped command refuses the space: %v", err)
	}
	if ours, err := s.AgentArchived(t.Context(), page); err != nil || ours {
		t.Error("without the table the sync archived nothing:", ours, err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if string(storeBytes(t, path)) != string(before) {
		t.Error("a stopped read changed the space")
	}
	openAndClose(t, root)
	db, err := openColabSQLite(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version, tables int
	if err = db.QueryRowContext(t.Context(), "SELECT (SELECT user_version FROM pragma_user_version), (SELECT count(*) FROM sqlite_schema WHERE name='agent_pages')").Scan(&version, &tables); err != nil {
		t.Fatal(err)
	}
	// 30 is the schema of the release before this table.
	if version != 30 || tables != 1 {
		t.Fatalf("schema %d with %d tables", version, tables)
	}
}
