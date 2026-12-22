package colabstore

import (
	"path/filepath"
	"testing"
)

// A row leaves in the transaction that drops the text it was made from, so the
// list never names what a purge, a new epoch or a deletion took away.
func TestAPageDisplayLeavesWithItsText(t *testing.T) {
	for name, change := range map[string]string{
		"update purged":     "UPDATE receipts SET payload=NULL",
		"checkpoint purged": "UPDATE checkpoints SET payload=NULL",
		"new epoch":         "UPDATE pages SET epoch='2'",
		"page deleted":      "INSERT INTO page_deletions(page,revision,at_ms,actor_kind,actor) VALUES('page',2,1,'cli','x')",
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := fixtureStore(t)
			mustExec(t, t.Context(), s, pageDisplaySQL)
			mustAppend(t, s, fixtureEnvelope(1, Content), New)
			cp := fixtureEnvelope(1, Content)
			cp.Previous, cp.Hash = cp.Hash, [32]byte{8}
			mustCheckpoint(t, s, cp, New)
			mustExec(t, t.Context(), s, "INSERT INTO page_displays VALUES('page',x'01')")
			assertCount(t, s, "SELECT count(*) FROM page_displays", 1)
			mustExec(t, t.Context(), s, change)
			assertCount(t, s, "SELECT count(*) FROM page_displays", 0)
		})
	}
}

// The table takes no schema step: a space without it opens and gets it, and a
// stopped command reads such a space without rows.
func TestPageDisplaysTakeNoSchemaStep(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "colab", databaseName)
	openAndClose(t, root)
	editDatabase(t, path, "DROP TABLE page_displays")
	s, err := Read(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.RequireCurrentSchema(t.Context()); err != nil {
		t.Error(err)
	}
	if rows := s.Displays(t.Context(), &Keyring{}, "1", []CatalogPage{{ID: "page", Epoch: "1", Revision: "v1:x"}}); len(rows) != 0 {
		t.Error(rows)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	openAndClose(t, root)
	editDatabase(t, path, "DELETE FROM page_displays") // the table is back
}
