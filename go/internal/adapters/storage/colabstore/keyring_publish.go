package colabstore

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const keyStagingPrefix = ".owner-"

// OpenKeyring keeps the native publication lock across cleanup and the
// create-only link. It never replaces an existing owner key.
func OpenKeyring(root string) (*Keyring, error) {
	layout, err := extstate.OpenLayout(root, "colab", stateFiles)
	if err != nil {
		return nil, err
	}
	dir, err := os.Open(layout.Directory)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	guard, err := lockPrivateFile(dir, keyringLockName, ErrKeyringBusy)
	if err != nil {
		return nil, err
	}
	defer guard.Close()
	if err := discardStaleKeys(dir); err != nil {
		return nil, err
	}
	key, err := readKeyring(dir)
	if !errors.Is(err, os.ErrNotExist) {
		return key, err
	}
	if err := publishOwnerKey(dir, layout.Directory); err != nil {
		return nil, err
	}
	return readKeyring(dir)
}

func discardStaleKeys(dir *os.File) error {
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	removed := false
	for _, entry := range entries {
		suffix, match := strings.CutPrefix(entry.Name(), keyStagingPrefix)
		if !match || len(suffix) != 32 || strings.ContainsAny(suffix, "ABCDEF") {
			continue
		}
		if _, err := hex.DecodeString(suffix); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !privateFile(info) {
			return errUnsafeFile
		}
		if info.Size() > ed25519.SeedSize {
			return ErrInvalidOwnerKey
		}
		if err := sys.UnlinkEntry(dir, entry.Name(), false); err != nil {
			return err
		}
		removed = true
	}
	if removed {
		return dir.Sync()
	}
	return nil
}

func publishOwnerKey(dir *os.File, path string) error {
	var seed [ed25519.SeedSize]byte
	var nonce [16]byte
	if _, err := rand.Read(seed[:]); err != nil {
		return err
	}
	defer clear(seed[:])
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	stage := keyStagingPrefix + hex.EncodeToString(nonce[:])
	file, err := sys.OpenEntryNoFollow(dir, stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	publishErr := writeAndLinkOwnerKey(file, path, stage, seed[:])
	// Match native's failure order: cleanup and directory sync precede any
	// write or link failure so a failed publication leaves no abandoned key.
	if err := sys.UnlinkEntry(dir, stage, false); err != nil {
		return err
	}
	if err := dir.Sync(); err != nil {
		return err
	}
	return publishErr
}

func writeAndLinkOwnerKey(file *os.File, path, stage string, seed []byte) error {
	if _, err := file.Write(seed); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	// The private directory is already admitted. Link never replaces a key;
	// another publisher's existing destination wins.
	err := os.Link(filepath.Join(path, stage), filepath.Join(path, ownerKeyName))
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}
