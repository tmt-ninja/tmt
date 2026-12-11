//go:build darwin || linux

package skills

import (
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const OwnersFile = "skill-owners.json"

var errInvalidOwners = errors.New("Invalid skill owner registry; preserve it for inspection.")

type OwnerRecord struct {
	Owner   string   `json:"owner"`
	Digest  string   `json:"digest"`
	Targets []string `json:"targets"`
}

// Match native serde field order in the shared owner ledger.
type ownerDocument struct {
	Version uint32                 `json:"version"`
	Skills  map[string]OwnerRecord `json:"skills"`
}

func ValidOwner(owner string) bool {
	return ValidOwnedName(owner) && len(owner) <= 32 && owner[0] >= 'a' && owner != "core"
}

// ReadOwners is the bounded native ledger projection shared by inventory and publication.
func ReadOwners(global string) (map[string]OwnerRecord, error) {
	path := filepath.Join(global, OwnersFile)
	// Native read_owners (skill_installation/owned.rs :338-392) keeps a
	// system error as it is: only an entry that is not a regular file, a
	// file over the bound and a document of the wrong shape are the invalid
	// registry.
	system := func(err error) error {
		return fmt.Errorf("Could not read skill owner registry %s: %s", path, sys.IOErrorText(err))
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return make(map[string]OwnerRecord), nil
	}
	if err != nil {
		return nil, system(err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("Could not read skill owner registry %s: %w", path, errInvalidOwners)
	}
	data, err := readInventoryIndex(path)
	// An open or read that the system refused; the bound and the regular
	// file rule are not path errors.
	if refused := (*fs.PathError)(nil); errors.As(err, &refused) {
		return nil, system(err)
	}
	if err != nil {
		return nil, fmt.Errorf("Could not read skill owner registry %s: %w", path, errInvalidOwners)
	}
	var doc ownerDocument
	var entries map[string]any
	if json.Unmarshal(data, &entries) != nil || len(entries) != 2 || json.Unmarshal(data, &doc) != nil || doc.Version != 1 || doc.Skills == nil {
		return nil, fmt.Errorf("Could not read skill owner registry %s: %w", path, errInvalidOwners)
	}
	for name, record := range doc.Skills {
		if !ValidOwnedName(name) || !ValidOwner(record.Owner) || len(record.Digest) != 64 ||
			filepath.Base(record.Digest) != record.Digest || record.Targets == nil ||
			slices.ContainsFunc(record.Targets, func(path string) bool { return !filepath.IsAbs(path) }) {
			return nil, fmt.Errorf("Could not read skill owner registry %s: %w", path, errInvalidOwners)
		}
	}
	return doc.Skills, nil
}

func EncodeOwners(owners map[string]OwnerRecord) ([]byte, error) {
	data, err := json.Marshal(ownerDocument{Skills: owners, Version: 1}, json.Deterministic(true))
	if err != nil || len(data) > inventoryIndexLimit {
		return nil, errInvalidOwners
	}
	return data, nil
}
