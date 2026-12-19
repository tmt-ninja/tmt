package proof

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// What a commit costs that also survives a power cut.
func TestCommitCost(t *testing.T) {
	for _, c := range []struct{ name, pragmas string }{
		{"as today: rollback journal", "_pragma=journal_mode(DELETE)&_pragma=synchronous(FULL)"},
		{"rollback journal, to the disk", "_pragma=journal_mode(DELETE)&_pragma=synchronous(FULL)&_pragma=fullfsync(1)"},
		{"write-ahead log", "_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"},
		{"write-ahead log, to the disk", "_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=fullfsync(1)&_pragma=checkpoint_fullfsync(1)"},
	} {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "p.db")+"?"+c.pragmas+"&_txlock=immediate")
		must(t, err)
		db.SetMaxOpenConns(1)
		_, err = db.Exec("CREATE TABLE a(id INTEGER PRIMARY KEY, v BLOB); CREATE TABLE b(id INTEGER PRIMARY KEY, v BLOB); INSERT INTO b VALUES(1,zeroblob(500))")
		must(t, err)
		var took []time.Duration
		for n := range 200 {
			start := time.Now()
			tx, err := db.Begin()
			must(t, err)
			_, err = tx.Exec("INSERT INTO a VALUES(?,zeroblob(300))", n)
			must(t, err)
			_, err = tx.Exec("UPDATE b SET v=zeroblob(500+?)", n%7)
			must(t, err)
			must(t, tx.Commit())
			took = append(took, time.Since(start))
		}
		db.Close()
		slices.Sort(took)
		t.Logf("%-32s median %8v, 95%% %8v, most %v", c.name, took[100].Round(10*time.Microsecond), took[190].Round(10*time.Microsecond), took[199].Round(10*time.Microsecond))
	}
	one := Applied{Rev: 12345, Writer: "00000000-0000-4000-8000-000000000001", Seq: 678, Ops: []Op{{ID: blockID(1), Text: Delta{{Keep: 120}, {Insert: "a few words "}}}}}
	fmt.Println("one typing change is", len(mustJSON(t, one)), "bytes")
}

func mustJSON(t testing.TB, v any) []byte {
	t.Helper()
	raw, err := jsonOf(v)
	must(t, err)
	return raw
}

func jsonOf(v any) ([]byte, error) { return json.Marshal(v) }
