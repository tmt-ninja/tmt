package install

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const providerModMarker = ".tmt-managed.json"

type providerModState string

const (
	modAbsent  providerModState = "absent"
	modCurrent providerModState = "current"
	modStale   providerModState = "stale"
	modForeign providerModState = "foreign"
)

type providerModFile struct {
	name string
	body []byte
}

type providerMod struct {
	target     string
	files      []providerModFile
	strictTree bool
}

type providerMarker struct {
	Owner  string  `json:"owner"`
	Digest *string `json:"digest"`
}

func (mod providerMod) digest() string {
	hash := sha256.New()
	for _, file := range mod.files {
		fmt.Fprintf(hash, "%s\x00%d\x00", file.name, len(file.body))
		hash.Write(file.body)
	}
	return fmt.Sprintf("%x", hash.Sum(nil))
}

func (mod providerMod) state() (providerModState, error) {
	parent := filepath.Dir(mod.target)
	info, err := os.Lstat(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return modAbsent, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return modForeign, nil
	}
	root, err := os.OpenRoot(parent)
	if err != nil {
		return "", err
	}
	defer root.Close()
	return mod.stateAt(root, filepath.Base(mod.target))
}

func (mod providerMod) stateAt(root *os.Root, name string) (providerModState, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return modAbsent, nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return modForeign, nil
	}
	directory, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer directory.Close()
	marker, ok := readProviderMarker(directory)
	if !ok {
		return modForeign, nil
	}
	if mod.strictTree {
		if err := fs.WalkDir(root.FS(), name, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if info.Mode()&os.ModeSymlink != 0 || !sys.FileOwnedByEffectiveUser(info) {
				return fmt.Errorf("Refusing linked or unowned Claude allowance entry: %s", filepath.Join(filepath.Dir(mod.target), path))
			}
			return nil
		}); err != nil {
			return "", err
		}
	}
	if *marker.Digest != mod.digest() {
		return modStale, nil
	}
	for _, file := range mod.files {
		if !bytes.Equal(readProviderFile(directory, file.name, len(file.body)+1), file.body) {
			return modStale, nil
		}
	}
	return modCurrent, nil
}

func readProviderMarker(directory *os.File) (providerMarker, bool) {
	body := readProviderFile(directory, providerModMarker, 4096)
	var marker providerMarker
	err := json.Unmarshal(body, &marker, json.RejectUnknownMembers(true))
	return marker, err == nil && marker.Owner == "tmt" && marker.Digest != nil
}

func readProviderFile(directory *os.File, name string, limit int) []byte {
	parts := strings.Split(name, "/")
	for _, component := range parts[:len(parts)-1] {
		child, err := sys.OpenEntryNoFollow(directory, component, os.O_RDONLY, 0)
		if err != nil {
			return nil
		}
		defer child.Close()
		info, err := child.Stat()
		if err != nil || !info.IsDir() {
			return nil
		}
		directory = child
	}
	file, err := sys.OpenEntryNoFollow(directory, parts[len(parts)-1], os.O_RDONLY, 0)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil || len(body) > limit {
		return nil
	}
	return body
}

func (mod providerMod) publish(expected providerModState) error {
	if expected != modAbsent && expected != modStale {
		return errors.New("The provider extension cannot be replaced.")
	}
	root, err := mod.publicationRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	return mod.publishAt(root, expected)
}

func (mod providerMod) publishAt(root *os.Root, expected providerModState) error {
	name := filepath.Base(mod.target)
	stage := ".tmt-mod-" + rand.Text()
	if err := root.Mkdir(stage, 0755); err != nil {
		return err
	}
	defer root.RemoveAll(stage)
	for _, file := range mod.files {
		path := filepath.Join(stage, file.name)
		if err := root.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		if err := writeStagedNativeFile(root, path, file.body, 0600); err != nil {
			return err
		}
	}
	digest := mod.digest()
	body, err := json.Marshal(providerMarker{Owner: "tmt", Digest: &digest})
	if err != nil {
		return err
	}
	if err := writeStagedNativeFile(root, filepath.Join(stage, providerModMarker), body, 0600); err != nil {
		return err
	}
	state, err := mod.stateAt(root, name)
	if err != nil {
		return err
	}
	if state != expected {
		return fmt.Errorf("%s changed while it was being replaced; it was left as it is.", mod.target)
	}
	if state == modAbsent {
		return root.Rename(stage, name)
	}
	old := ".tmt-mod-old-" + rand.Text()
	if err := root.Rename(name, old); err != nil {
		return err
	}
	prior, err := mod.stateAt(root, old)
	if err != nil || prior == modForeign || prior == modAbsent {
		return errors.Join(fmt.Errorf("%s changed while it was being replaced; it was left as it is.", mod.target),
			err, root.Rename(old, name))
	}
	if err := root.Rename(stage, name); err != nil {
		return errors.Join(err, root.Rename(old, name))
	}
	return root.RemoveAll(old)
}

func (mod providerMod) publicationRoot() (*os.Root, error) {
	parent := filepath.Dir(mod.target)
	if !mod.strictTree {
		if err := os.MkdirAll(parent, 0755); err != nil {
			return nil, err
		}
		return os.OpenRoot(parent)
	}
	// Claude's setup and refresh routes: a link above the provider directory
	// is followed, as native's create_dir_all and rename do (Ben's decision
	// 12-08). The directory opened is pinned, and the mod's own parent must
	// be a real directory in it: a linked one is foreign to native
	// (setup/provider_mod.rs state_for_files :100-105) and never written.
	config, err := os.OpenRoot(filepath.Dir(parent))
	if err != nil {
		return nil, err
	}
	defer config.Close()
	name := filepath.Base(parent)
	if err := config.Mkdir(name, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	changed := fmt.Errorf("%s changed while it was being replaced; it was left as it is.", mod.target)
	info, err := config.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, changed
	}
	// The name is resolved again by the open, and os.Root follows a link
	// that stays inside it: the directory opened must be the one judged.
	root, err := config.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	if opened, err := root.Stat("."); err != nil || !os.SameFile(opened, info) {
		root.Close()
		return nil, changed
	}
	return root, nil
}

// Match the directory used for publication to an independent no-follow walk.
func openUnlinkedSetupRoot(path string) (*os.Root, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	if err := confirmUnlinkedSetupRoot(root, path); err != nil {
		root.Close()
		return nil, err
	}
	return root, nil
}

func confirmUnlinkedSetupRoot(root *os.Root, path string) error {
	separator := string(filepath.Separator)
	dir, err := os.Open(separator)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	for _, part := range strings.Split(strings.TrimPrefix(path, separator), separator) {
		child, err := sys.OpenEntryNoFollow(dir, part, os.O_RDONLY, 0)
		if err != nil {
			return err
		}
		_ = dir.Close()
		dir = child
	}
	want, err := dir.Stat()
	if err != nil {
		return err
	}
	got, err := root.Stat(".")
	if err != nil {
		return err
	}
	if !want.IsDir() || !os.SameFile(got, want) {
		return fmt.Errorf("Claude setup directory changed: %s", path)
	}
	return nil
}

// requireUnlinkedSetupPath checks existing components before any setup writes.
// A missing suffix can be created by the approved publication.
func requireUnlinkedSetupPath(path string) error {
	current := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(path, current), current) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("Refusing linked Claude setup path: %s", current)
		}
	}
	return nil
}

// removeClaudeSetup removes TMT's copy. Claude's setup and refresh routes
// follow a link above the provider directory, as native's take does
// (setup/provider_mod.rs :388); uninstall's hook removal still refuses one.
func (mod providerMod) removeClaudeSetup(followAncestors bool) error {
	open := os.OpenRoot
	if !followAncestors {
		if err := requireUnlinkedSetupPath(mod.target); err != nil {
			return err
		}
		open = openUnlinkedSetupRoot
	}
	root, err := open(filepath.Dir(mod.target))
	if err != nil {
		return err
	}
	defer root.Close()
	name := filepath.Base(mod.target)
	old := ".tmt-mod-old-" + rand.Text()
	if err := root.Rename(name, old); err != nil {
		return err
	}
	// Recheck the directory actually moved before deleting it.
	state, err := mod.stateAt(root, old)
	if err != nil || state == modAbsent || state == modForeign {
		if err == nil {
			err = errors.New("The Claude allowance module changed during removal.")
		}
		return errors.Join(err, root.Rename(old, name))
	}
	return root.RemoveAll(old)
}
