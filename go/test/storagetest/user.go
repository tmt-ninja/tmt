package storagetest

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// RecordUser makes an existing identity of the root in dir the user, as they
// do in their own terminal: the user mark and user.name. The commands refuse
// that to an agent, so a fixture cannot use them when an agent runs the test.
func RecordUser(t testing.TB, dir, name string) {
	t.Helper()
	ConfigureUserName(t, dir, name)
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName), Config: filepath.Join(dir, "config.json")}
	store, err := storage.Open(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Write(context.Background(), func(tx ports.StoreTx) error {
		identity, err := core.ResolveIdentity(tx.Identities(), name)
		if err != nil {
			return err
		}
		if identity == nil {
			return core.ErrIdentityInactive
		}
		value := "true"
		_, err = tx.Identities().ApplyMetadata(identity.ID, []core.MetadataChange{{Key: core.UserMark, Value: &value}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// ConfigureUserName writes user.name into the root in dir, which has no
// config yet. The root itself may still be missing.
func ConfigureUserName(t testing.TB, dir, name string) {
	t.Helper()
	config, err := json.Marshal(map[string]any{"user": map[string]string{"name": name}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the fixture already has a config: %v", err)
	}
	if err := os.WriteFile(path, config, 0o600); err != nil {
		t.Fatal(err)
	}
}
