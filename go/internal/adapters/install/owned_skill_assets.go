//go:build darwin || linux

package install

import (
	"crypto/rand"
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
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func ownedSkillDigest(name string, files []SkillFile) string {
	files = slices.Clone(files)
	slices.SortFunc(files, func(a, b SkillFile) int { return strings.Compare(a.Path, b.Path) })
	hash := sha256.New()
	write := func(part string) {
		hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(part))))
		io.WriteString(hash, part)
	}
	write(name)
	for _, file := range files {
		write(file.Path)
		write(file.Content)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func ownedSkillPath(assets, owner, digest, name string) string {
	return filepath.Join(assets, "owners", owner, digest, name)
}

func materializeOwnedSkill(state *os.Root, owner, digest string, skill OwnedSkill) error {
	version := filepath.Join(skillAssetDir, "owners", owner, digest)
	if err := ensureOwnedDirectories(state, version); err != nil {
		return err
	}
	destination := filepath.Join(version, skill.Name)
	if _, err := state.Lstat(destination); err == nil {
		if verifyOwnedSkill(state, destination, skill.Name, digest) {
			return nil
		}
		return fmt.Errorf("Owned skill source was modified: %s", filepath.Join(state.Name(), destination))
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	stage := filepath.Join(filepath.Dir(version), ".stage-"+rand.Text())
	// The stage becomes the skill's directory: 0755 less the umask, which is
	// native's result under the usual umask (skill_installation/owned.rs :431-445 asks for the
	// process default with fs::create_dir; under a umask that leaves group or
	// other write, Go stays the stricter one).
	if err := state.Mkdir(stage, 0755); err != nil {
		return err
	}
	defer state.RemoveAll(stage)
	staged, err := state.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer staged.Close()
	for _, file := range skill.Files {
		if err := ensureOwnedDirectories(staged, filepath.Dir(file.Path)); err != nil {
			return err
		}
		handle, err := staged.OpenFile(file.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if err != nil {
			return err
		}
		_, writeErr := handle.WriteString(file.Content)
		if err := errors.Join(writeErr, handle.Sync(), handle.Close()); err != nil {
			return err
		}
	}
	return state.Rename(stage, destination)
}

func ensureOwnedDirectories(root *os.Root, directory string) error {
	if directory == "." {
		return nil
	}
	path := ""
	for part := range strings.SplitSeq(directory, "/") {
		path = filepath.Join(path, part)
		if err := root.Mkdir(path, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if info, err := root.Lstat(path); err != nil || !info.IsDir() {
			return fmt.Errorf("Managed skill directory is not a directory: %s", filepath.Join(root.Name(), path))
		}
	}
	return nil
}

// Only a digest-verified source proves ownership. A missing version can
// still be recognized through the native ledger and exact store coordinate.
func ownedTargetHolder(assets, target string, owners map[string]skills.OwnerRecord) (owner string, exists bool, err error) {
	info, err := os.Lstat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return "", true, nil
	}
	raw, err := os.Readlink(target)
	if err != nil {
		return "", true, err
	}
	source := absoluteFrom(filepath.Dir(target), raw)
	if filepath.Base(source) != filepath.Base(target) {
		return "", true, nil
	}
	global := filepath.Dir(assets)
	if resolved, resolveErr := resolveExistingAncestors(source); resolveErr == nil &&
		skills.OwnsSource(home.Root{Dir: global}, resolved) {
		return "core", true, nil
	}
	holder := verifyOwnedSkillSource(assets, source, owners)
	if holder == "" {
		if moved := relocatedOwnedSource(global, source); moved != "" {
			if info, err := os.Lstat(moved); err == nil && info.IsDir() {
				if skills.OwnsSource(home.Root{Dir: global}, moved) {
					return "core", true, nil
				}
				holder = verifyOwnedSkillSource(assets, moved, owners)
			}
		}
	}
	return holder, true, nil
}

// editedOwnedSource returns the owner's store copy behind a link when its files no
// longer match the digest they were installed with, and "" for every other target.
func editedOwnedSource(assets, target, owner string, owners map[string]skills.OwnerRecord) string {
	raw, err := os.Readlink(target)
	if err != nil {
		return ""
	}
	source, err := resolveExistingAncestors(absoluteFrom(filepath.Dir(target), raw))
	if err != nil || filepath.Dir(filepath.Dir(source)) != filepath.Join(assets, "owners", owner) || filepath.Base(source) != filepath.Base(target) {
		return ""
	}
	if info, err := os.Lstat(source); err != nil || !info.IsDir() || verifyOwnedSkillSource(assets, source, owners) != "" {
		return ""
	}
	return source
}

func verifyOwnedSkillSource(assets, source string, owners map[string]skills.OwnerRecord) string {
	// Native owned_source (owned.rs :226-262) compares resolved paths: the
	// directory above the owner's with the store's owners directory, and the
	// source with its canonical coordinate. A link written through an alias
	// of the store keeps its owner; a path that only resolves into the store
	// from elsewhere proves nothing.
	version := filepath.Dir(source)
	owner := filepath.Dir(version)
	above, err := resolveExistingAncestors(filepath.Dir(owner))
	if err != nil {
		return ""
	}
	store, err := resolveExistingAncestors(filepath.Join(assets, "owners"))
	if err != nil || above != store {
		return ""
	}
	if assets, err = resolveExistingAncestors(assets); err != nil {
		return ""
	}
	canonical := filepath.Join(assets, "owners", filepath.Base(owner), filepath.Base(version), filepath.Base(source))
	if resolved, err := resolveExistingAncestors(source); err != nil || resolved != canonical {
		return ""
	}
	path, err := filepath.Rel(assets, canonical)
	if err != nil {
		return ""
	}
	parts := strings.Split(path, "/")
	if len(parts) != 4 || parts[0] != "owners" || !skills.ValidOwner(parts[1]) ||
		len(parts[2]) != 64 || !skills.ValidOwnedName(parts[3]) {
		return ""
	}
	if _, err := hex.DecodeString(parts[2]); err != nil {
		return ""
	}
	root, err := os.OpenRoot(assets)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && owners[parts[3]].Owner == parts[1] {
			return parts[1]
		}
		return ""
	}
	defer root.Close()
	for i := 1; i <= 3; i++ {
		info, err := root.Lstat(filepath.Join(parts[:i]...))
		if errors.Is(err, fs.ErrNotExist) && owners[parts[3]].Owner == parts[1] {
			return parts[1]
		}
		if err != nil || !info.IsDir() {
			return ""
		}
	}
	if verifyOwnedSkill(root, path, parts[3], parts[2]) {
		return parts[1]
	}
	return ""
}

func verifyOwnedSkill(root *os.Root, path, name, digest string) bool {
	if info, err := root.Lstat(path); err != nil || !info.IsDir() {
		return false
	}
	tree, err := root.OpenRoot(path)
	if err != nil {
		return false
	}
	defer tree.Close()
	matches, err := ownedSkillSourceMatches(tree, name, digest)
	return err == nil && matches
}

func currentOwnedSkillSource(path, name, digest string) (bool, error) {
	tree, err := openUnlinkedSetupRoot(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer tree.Close()
	return ownedSkillSourceMatches(tree, name, digest)
}

func ownedSkillSourceMatches(tree *os.Root, name, digest string) (bool, error) {
	directory, err := tree.Open(".")
	if err != nil {
		return false, err
	}
	defer directory.Close()
	var files []SkillFile
	budget := maxOwnedFiles * 256
	if err := readOwnedTree(directory, ".", &files, &budget); err != nil {
		return false, err
	}
	return ownedSkillDigest(name, files) == digest, nil
}

func readOwnedTree(directory *os.File, path string, files *[]SkillFile, budget *int) error {
	entries, err := directory.ReadDir(*budget + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	*budget -= len(entries)
	if *budget < 0 {
		return errors.New("owned skill tree is too large")
	}
	for _, entry := range entries {
		child := filepath.Join(path, entry.Name())
		if !validOwnedFile(child) {
			return errors.New("invalid entry in owned skill")
		}
		if entry.IsDir() {
			dir, err := sys.OpenEntryNoFollow(directory, entry.Name(), os.O_RDONLY, 0)
			if err != nil {
				return err
			}
			err = readOwnedTree(dir, child, files, budget)
			dir.Close()
			if err != nil {
				return err
			}
		} else {
			content, err := readOwnedSkillFile(directory, entry)
			if err != nil || len(*files) >= maxOwnedFiles {
				return errors.New("unexpected entry in an owned skill")
			}
			*files = append(*files, SkillFile{Path: child, Content: string(content)})
		}
	}
	return nil
}

func readOwnedSkillFile(directory *os.File, entry fs.DirEntry) ([]byte, error) {
	if !entry.Type().IsRegular() {
		return nil, errors.New("owned skill file is not regular")
	}
	handle, err := sys.OpenEntryNoFollow(directory, entry.Name(), os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	if info, err := handle.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("owned skill file is not regular")
	}
	data, err := io.ReadAll(io.LimitReader(handle, maxOwnedFileBytes+1))
	if len(data) > maxOwnedFileBytes {
		return nil, errors.New("owned skill file is too large")
	}
	return data, err
}

func relocatedOwnedSource(global, source string) string {
	if filepath.Base(global) != "tmt" {
		return ""
	}
	parent := filepath.Dir(global)
	former := []string{filepath.Join(parent, "tmux-team")}
	if filepath.Base(parent) == ".config" {
		former = append(former, filepath.Join(filepath.Dir(parent), ".tmux-team"))
	}
	for _, path := range former {
		suffix, err := filepath.Rel(filepath.Join(path, skillAssetDir), source)
		if err != nil || !filepath.IsLocal(suffix) {
			continue
		}
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			return filepath.Join(global, skillAssetDir, suffix)
		}
	}
	return ""
}
