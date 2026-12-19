package remotestore

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestObjectBackupDuringWrite(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	root := t.TempDir()
	store, err := OpenServing(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ledger, err := store.OpenObjectLedger(ctx)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(root, "first", "objects.db")
	// Keep an IMMEDIATE transaction open across the entire online copy. A
	// backup which tries to take the writer or serve lease cannot pass.
	err = ledger.Use(func(db *sql.DB, _ string) error {
		if _, err := db.ExecContext(ctx, `PRAGMA user_version=1;
			CREATE TABLE namespaces(extension,namespace,state);
			CREATE TABLE intents(extension,namespace,phase);
			INSERT INTO namespaces VALUES ('colab',1,'open'),('colab',2,'removed');
			INSERT INTO intents VALUES ('colab',1,'committed'),('colab',1,'staging'),('colab',2,'committed');`); err != nil {
			return err
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, "UPDATE intents SET phase='committed' WHERE phase='staging'"); err != nil {
			return err
		}
		got, err := BackupObjects(ctx, root, output)
		if err != nil {
			return err
		}
		if got.Objects != 1 || got.SchemaVersion != 1 || got.Bytes <= 0 || got.Path != output {
			t.Fatalf("snapshot included pending change: %+v", got)
		}
		return tx.Commit()
	})
	if err != nil {
		t.Fatal(err)
	}
	if other, err := OpenServing(ctx, root); !errors.Is(err, errAlreadyRun) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("lost serving lease: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := BackupObjects(ctx, root, filepath.Join(root, "second", "objects.db"))
	if err != nil || got.Objects != 2 {
		t.Fatalf("stopped snapshot = %+v, %v", got, err)
	}
	if _, err := BackupObjects(ctx, root, output); !errors.Is(err, ErrBackupDestination) {
		t.Fatalf("overwrite: %v", err)
	}
	if _, err := BackupObjects(ctx, root, filepath.Join(root, "remote", "objects.db-journal")); err != ErrBackupDestination {
		t.Fatalf("live journal destination: %v", err)
	}
	first, err := checkObjectBackup(ctx, filepath.Dir(output), filepath.Base(output))
	if err != nil || first.Objects != 1 {
		t.Fatalf("original changed: %+v %v", first, err)
	}
}

func TestObjectBackupRefusals(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"existing", ErrBackupDestination},
		{"partial", ErrBackupDestination},
		{"public", ErrBackupDestination},
		{"bad-copy", ErrBackupIntegrity},
		{"copy-error", ErrBackupCopy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "objects.db")
			keep := ""
			switch tc.name {
			case "existing":
				keep = path
			case "partial":
				keep = path + ".part"
			case "public":
				if err := os.Chmod(dir, 0755); err != nil {
					t.Fatal(err)
				}
			}
			if keep != "" {
				if err := os.WriteFile(keep, []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, err := publishObjectBackup(t.Context(), path, func(part string) error {
				if tc.name == "copy-error" {
					return errors.New("private detail")
				}
				if tc.name != "bad-copy" {
					t.Fatal("copy should not start")
				}
				return os.WriteFile(part, []byte("corrupt private detail"), 0600)
			})
			if err != tc.want {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			for _, p := range []string{path, path + ".part"} {
				b, err := os.ReadFile(p)
				if p == keep {
					if err != nil || string(b) != "keep" {
						t.Fatalf("clobbered %s", p)
					}
				} else if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("left %s: %v", p, err)
				}
			}
		})
	}
}

func TestObjectBackupNoReplaceAtPublication(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "objects.db")
	if err := os.WriteFile(path+".part", []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("other owner"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := publishObjectFile(path+".part", path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("publish collision: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "other owner" {
		t.Fatalf("overwrote destination: %v", err)
	}
}

func TestObjectBackupMissingLedger(t *testing.T) {
	root := t.TempDir()
	store, err := OpenServing(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := BackupObjects(t.Context(), root, filepath.Join(root, "copy", "backup.db")); err != ErrBackupSource {
		t.Fatalf("missing ledger: %v", err)
	}
	for _, leaf := range []string{"remote/objects.db", "copy"} {
		if _, err := os.Stat(filepath.Join(root, leaf)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created %s: %v", leaf, err)
		}
	}
}
