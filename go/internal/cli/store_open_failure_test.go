package cli

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// A store that does not open says why, or neither a person nor a log can tell
// a lock from a damaged file (#9426).
func TestAStoreThatDoesNotOpenSaysWhy(t *testing.T) {
	for _, c := range []struct {
		name, want string
		suggestion bool
		breakIt    func(*testing.T, home.Root)
	}{
		{"locked", "Could not open identity storage. Another process holds the store locked.", true, func(t *testing.T, root home.Root) {
			db, err := sql.Open("sqlite", "file:"+root.Database+"?_pragma=locking_mode(EXCLUSIVE)")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			db.SetMaxOpenConns(1)
			if _, err := db.Exec("PRAGMA journal_mode=DELETE; BEGIN EXCLUSIVE"); err != nil {
				t.Fatal(err)
			}
		}},
		{"damaged", "Could not open identity storage. The store's file is damaged.", false, func(t *testing.T, root home.Root) {
			for _, suffix := range []string{"-wal", "-shm"} {
				_ = os.Remove(root.Database + suffix)
			}
			if err := os.WriteFile(root.Database, []byte(strings.Repeat("no database ", 1000)), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"refused", "Could not open identity storage. Access to the store was refused.", false, func(t *testing.T, root home.Root) {
			if err := os.Chmod(root.Dir, 0o500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(root.Dir, 0o700) })
		}},
		{"another cause", "Could not open identity storage. Cause: ", false, func(t *testing.T, root home.Root) {
			if err := os.Remove(root.Database); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(root.Database, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir() + "/state"
			root := home.Root{Dir: dir, Database: dir + "/" + home.DatabaseName}
			store, err := storage.Open(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			c.breakIt(t, root)
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			report := withIdentityStore(ctx, root, nil, bindingFailure("IDENTITY_ERROR", "Could not open identity storage.", 1),
				func(ports.Store) output.Report { t.Fatal("the store opened"); return nil })
			failure, ok := report.(*output.Failure)
			if !ok || failure.Code != "IDENTITY_ERROR" || failure.Status != 1 || !strings.HasPrefix(failure.Message, c.want) ||
				(failure.Suggestion != "") != c.suggestion {
				t.Fatalf("%+v", report)
			}
		})
	}
}
