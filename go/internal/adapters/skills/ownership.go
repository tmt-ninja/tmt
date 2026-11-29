package skills

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// FormerMain is the retired core skill name. It only appears in ownership
// checks and never in the active bundle.
const FormerMain = "tmux-team"

var historicalBundle = [...]string{"tmt", "tmt-inbox", "tmt-office", "tmt-prop-create", "tmt-avatar-create"}

// OwnsSource checks a resolved link coordinate against the selected home's
// exact managed store. A retired source must have surviving, unedited bytes.
// A missing active generation is safe to republish because it has no bytes.
func OwnsSource(root home.Root, source string) bool {
	name := filepath.Base(source)
	if name != FormerMain && !slices.Contains(names[:], name) {
		return false
	}
	version := filepath.Dir(source)
	digest := filepath.Base(version)
	if filepath.Dir(version) != filepath.Join(root.Dir, assets) || len(digest) != sha256.Size*2 {
		return false
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return false
	}
	directory, err := os.Open(root.Dir)
	if err != nil {
		return false
	}
	defer directory.Close()
	store, err := openSkillDirectory(directory, assets)
	if errors.Is(err, fs.ErrNotExist) {
		return name != FormerMain
	}
	if err != nil {
		return false
	}
	defer store.Close()
	generation, err := openSkillDirectory(store, digest)
	if errors.Is(err, fs.ErrNotExist) {
		return name != FormerMain
	}
	if err != nil {
		return false
	}
	defer generation.Close()

	entries, err := generation.ReadDir(len(historicalBundle) + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	inventory := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			return false
		}
		inventory = append(inventory, entry.Name())
	}
	if len(inventory) == 1 && inventory[0] == name && (name == names[0] || name == FormerMain) {
		body, err := readSkillBody(generation, name)
		return err == nil && fmt.Sprintf("%x", sha256.Sum256(body)) == digest
	}
	if len(inventory) < len(names) || len(inventory) > len(historicalBundle) {
		return false
	}
	layout := slices.Clone(historicalBundle[:len(inventory)])
	switch {
	case name == FormerMain || name == names[1] && slices.Contains(inventory, FormerMain):
		layout[0] = FormerMain
	}
	expected := slices.Clone(layout)
	slices.Sort(expected)
	slices.Sort(inventory)
	if !slices.Equal(inventory, expected) {
		return false
	}
	hash := sha256.New()
	for _, skill := range layout {
		body, err := readSkillBody(generation, skill)
		if err != nil {
			return false
		}
		hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(body))))
		hash.Write(body)
	}
	return fmt.Sprintf("%x", hash.Sum(nil)) == digest
}

func openSkillDirectory(parent *os.File, name string) (*os.File, error) {
	child, err := sys.OpenEntryNoFollow(parent, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	info, err := child.Stat()
	if err != nil || !info.IsDir() {
		child.Close()
		return nil, errors.Join(err, fmt.Errorf("invalid managed skill directory %s", name))
	}
	return child, nil
}

func readSkillBody(generation *os.File, name string) ([]byte, error) {
	dir, err := openSkillDirectory(generation, name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) != 1 || entries[0].Name() != "SKILL.md" || !entries[0].Type().IsRegular() {
		return nil, errors.New("invalid managed skill inventory")
	}
	body, err := sys.OpenEntryNoFollow(dir, "SKILL.md", os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	info, err := body.Stat()
	const limit = 1 << 20
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.Join(err, errors.New("invalid managed skill body"))
	}
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if len(data) > limit {
		return nil, errors.New("oversized managed skill body")
	}
	return data, err
}
