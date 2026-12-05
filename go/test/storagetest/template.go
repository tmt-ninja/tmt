// Package storagetest seeds isolated Go database fixtures from a closed schema image.
package storagetest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// ReadOnlyOracleDSN gives private test readers the normal native SQLite
// connection wait. Use the fixture's existing context deadline for queries.
func ReadOnlyOracleDSN(database string) string {
	dsn := url.URL{Scheme: "file", Path: database,
		RawQuery: url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}.Encode()}
	return dsn.String()
}

// Seed creates an empty, fully migrated home at an absent child of a private
// temporary directory. Trial fixtures also receive the existing hook queue.
// The caller owns its environment and fixture contents.
func Seed(t testing.TB, dir string) home.Root {
	t.Helper()
	root, err := seed(dir)
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func seed(dir string) (home.Root, error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return home.Root{}, fmt.Errorf("fixture home requires a clean absolute path: %q", dir)
	}
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return home.Root{}, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil {
		return home.Root{}, err
	}
	within, err := filepath.Rel(temp, parent)
	if err != nil || !filepath.IsLocal(within) {
		return home.Root{}, fmt.Errorf("fixture home is outside the temporary directory: %q", dir)
	}
	root, err := fixtureHome(dir, filepath.Dir(dir))
	if err != nil {
		return home.Root{}, err
	}
	if err := os.Mkdir(root.Dir, 0700); err != nil {
		return home.Root{}, err
	}
	image, err := fixtureImage()
	if err != nil {
		return home.Root{}, err
	}
	if err := writeFixtureFile(root.Database, image.core); err != nil {
		return home.Root{}, err
	}
	if root.TrialNative {
		if err := writeFixtureFile(filepath.Join(root.Dir, fixtureQueueName), image.queue); err != nil {
			return home.Root{}, err
		}
	}
	return root, nil
}

func writeFixtureFile(path string, contents []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(contents)
	return errors.Join(err, file.Close())
}

func fixtureHome(dir, privateUserHome string) (home.Root, error) {
	return home.Resolve(func(key string) (string, bool) {
		return dir, key == home.EnvHome
	}, privateUserHome)
}

const fixtureQueueName = "hook-writes.db"

type storageImage struct{ core, queue []byte }

var fixtureImage = sync.OnceValues(buildFixtureImage)

func buildFixtureImage() (_ storageImage, err error) {
	temp, err := os.MkdirTemp("", "tmt-go-cli-storage-")
	if err != nil {
		return storageImage{}, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(temp)) }()
	root, err := fixtureHome(filepath.Join(temp, "state"), temp)
	if err != nil {
		return storageImage{}, err
	}
	// The bootstrap represents an already-migrated native root. Trial
	// opens must only see the completed copies, never do the provisioning.
	root.TrialNative = false
	store, err := storage.Open(context.Background(), root)
	if err != nil {
		return storageImage{}, err
	}
	if err := store.Close(); err != nil {
		return storageImage{}, err
	}

	queuePath := filepath.Join(root.Dir, fixtureQueueName)
	main, err := readFixtureImage(root.Database)
	if err != nil {
		return storageImage{}, err
	}
	queue, err := readFixtureImage(queuePath)
	if err != nil {
		return storageImage{}, err
	}
	return storageImage{core: main, queue: queue}, nil
}

func readFixtureImage(path string) ([]byte, error) {
	// The template has one owner and Close checkpoints the WAL. Check the
	// result before reading the main file so a partial image cannot escape.
	wal, err := os.Lstat(path + "-wal")
	if err == nil && wal.Size() != 0 {
		return nil, fmt.Errorf("storage fixture checkpoint left frames in %s-wal", filepath.Base(path))
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return os.ReadFile(path)
}
