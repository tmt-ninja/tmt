// Package schemacopy keeps a copy of a SQLite store from before a schema
// change, beside the store, so that the older program can be used again.
package schemacopy

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Copy is a kept copy: the schema version it holds and its file name.
type Copy struct {
	Version uint32
	Name    string
}

// Name is the file name of the copy that holds this schema version.
func Name(database string, version uint32) string {
	return filepath.Base(database) + ".pre-v" + strconv.FormatUint(uint64(version), 10) + ".bak"
}

// List names the kept copies of a store, the newest version first.
func List(path string) []Copy {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return nil
	}
	prefix := filepath.Base(path) + ".pre-v"
	var copies []Copy
	for _, entry := range entries {
		number, ok := strings.CutPrefix(entry.Name(), prefix)
		if !ok {
			continue
		}
		digits, ok := strings.CutSuffix(number, ".bak")
		parsed, err := strconv.ParseUint(digits, 10, 32)
		if ok && err == nil && entry.Name() == Name(path, uint32(parsed)) {
			copies = append(copies, Copy{uint32(parsed), entry.Name()})
		}
	}
	slices.SortFunc(copies, func(a, b Copy) int {
		return cmp.Compare(b.Version, a.Version)
	})
	return copies
}

// Take copies the store while the caller holds its writer reservation and has
// changed nothing yet. It reads through SQLite, so closing the reader cannot
// discard the caller's POSIX lock. It keeps the partial file's descriptor for
// the final sync, and publishes only after SQLite closed the destination.
func Take(ctx context.Context, path string, version uint32) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	target := Name(path, version)
	partial := target + ".partial"
	if err := sys.UnlinkEntry(dir, partial, false); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := sys.OpenEntryNoFollow(dir, partial, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	defer sys.UnlinkEntry(dir, partial, false)
	if err := read(ctx, path, filepath.Join(filepath.Dir(path), partial)); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := os.Rename(filepath.Join(filepath.Dir(path), partial), filepath.Join(filepath.Dir(path), target)); err != nil {
		return err
	}
	return dir.Sync()
}

func read(ctx context.Context, source, target string) error {
	moment, err := sqliteopen.Hold(ctx, source)
	if err != nil {
		return err
	}
	return errors.Join(moment.Copy(ctx, target), moment.Close())
}

// Tidy keeps the copy just taken and the newest other one. It follows the
// committed schema change and cannot turn it into a failed open.
func Tidy(path string, taken uint32) {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return
	}
	defer dir.Close()
	keepOther := true
	for _, kept := range List(path) {
		if kept.Version == taken {
			continue
		}
		if keepOther {
			keepOther = false
			continue
		}
		_ = sys.UnlinkEntry(dir, kept.Name, false)
	}
}
