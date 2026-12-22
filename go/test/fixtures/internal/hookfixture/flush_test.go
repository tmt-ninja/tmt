package hookfixture

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestQueueTimeoutNamesRowsAndFlusherStages(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(dir, "hook-writes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		"CREATE TABLE hook_writes(committed INTEGER NOT NULL)",
		"INSERT INTO hook_writes VALUES (0),(1)",
		"PRAGMA user_version=" + QueueVersion(),
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	log := "flusher_pid=7\nhook_flush=failed stage=storage\n"
	if err := os.WriteFile(filepath.Join(dir, "hook-flush-a.log"), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	err = waitQueue(dir, 0)
	want := `queued Stop was not acknowledged: queue rows=2 committed=1, last read <nil>, flusher logs 1 ["flusher_pid=7 hook_flush=failed stage=storage"]`
	if err == nil || err.Error() != want {
		t.Fatalf("timeout = %v, want %s", err, want)
	}
}
