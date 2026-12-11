//go:build darwin || linux

package skills

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/sys"
	textunicode "golang.org/x/text/encoding/unicode"
)

const inventoryScanLimit = 1024
const inventoryListLimit = 256
const inventorySkillFile = "SKILL.md"

type inventorySource struct {
	Kind   string `json:"group"`
	Plugin string `json:"plugin,omitempty"`
}

var inventorySources = [4]string{"tmt", "user", "plugin", "project"}

func (s inventorySource) debug() string {
	switch s.Kind {
	case "tmt":
		return "Tmt"
	case "user":
		return "User"
	case "plugin":
		return fmt.Sprintf("Plugin { plugin: %q }", s.Plugin)
	default:
		return "Project"
	}
}

type inventoryRoot struct {
	path   string
	source inventorySource
}

type inventoryCandidate struct {
	inventoryRoot
	name     string
	readPath string
}

type inventoryEntry struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Source      inventorySource `json:"source"`
}

// Inventory answers from directory and file metadata alone when the stamp
// matches. A changed inventory reads bounded skill front matter.
func Inventory(global string, driver *string, directory string, ifStamp *string, now func() uint64) (any, error) {
	roots, sigil, err := inventoryRoots(global, driver, directory)
	if err != nil {
		return nil, err
	}
	observed := now()
	assetRoot := filepath.Join(global, assets)
	stamp := inventoryStamp(roots, sigil, driver, assetRoot)
	// Field order follows native api/agent_skills.rs respond json! literals.
	if ifStamp != nil && *ifStamp == stamp {
		return struct {
			Unchanged    bool   `json:"unchanged"`
			RootsStamp   string `json:"rootsStamp"`
			ObservedAtMs uint64 `json:"observedAtMs"`
		}{true, stamp, observed}, nil
	}
	syntax := map[string]string{"kind": "unsupported"}
	if sigil != "" {
		syntax = map[string]string{"kind": "prefix", "sigil": sigil}
	}
	items := make([]inventoryEntry, 0)
	clipped := walkInventory(roots, assetRoot, func(candidate inventoryCandidate) {
		if item, ok := readInventoryEntry(candidate); ok {
			items = append(items, item)
		}
	})
	slices.SortStableFunc(items, func(a, b inventoryEntry) int {
		if order := cmp.Compare(slices.Index(inventorySources[:], a.Source.Kind), slices.Index(inventorySources[:], b.Source.Kind)); order != 0 {
			return order
		}
		if order := cmp.Compare(a.Source.Plugin, b.Source.Plugin); order != 0 {
			return order
		}
		return cmp.Compare(a.Name, b.Name)
	})
	items = slices.CompactFunc(items, func(a, b inventoryEntry) bool { return a.Name == b.Name && a.Source == b.Source })
	return struct {
		Syntax       map[string]string `json:"syntax"`
		Driver       *string           `json:"driver"`
		Skills       []inventoryEntry  `json:"skills"`
		Truncated    bool              `json:"truncated"`
		RootsStamp   string            `json:"rootsStamp"`
		ObservedAtMs uint64            `json:"observedAtMs"`
	}{syntax, driver, items[:min(len(items), inventoryListLimit)], clipped || len(items) > inventoryListLimit, stamp, observed}, nil
}

// Match the stamp byte recipe in native runtime/skills.rs.
func inventoryStamp(roots []inventoryRoot, sigil string, driver *string, assets string) string {
	digest := sha256.New()
	if sigil == "" {
		io.WriteString(digest, "Unsupported")
	} else {
		fmt.Fprintf(digest, "Prefix { sigil: '%s' }", sigil)
	}
	if driver == nil {
		io.WriteString(digest, "None")
	} else {
		fmt.Fprintf(digest, "Some(%q)", *driver)
	}
	stat := func(path string) {
		info, err := sys.FingerprintPath(path)
		if err != nil {
			io.WriteString(digest, "absent;")
			return
		}
		modified := time.Unix(0, info.ModifiedNS)
		fmt.Fprintf(digest, "%d:%d:%d:%d;", info.Size, modified.Unix(), modified.Nanosecond(), info.Inode)
	}
	for _, root := range roots {
		io.WriteString(digest, root.path)
		digest.Write([]byte{0})
		stat(root.path)
	}
	walkInventory(roots, assets, func(candidate inventoryCandidate) {
		io.WriteString(digest, candidate.path)
		io.WriteString(digest, candidate.source.debug())
		stat(candidate.path)
		stat(filepath.Join(candidate.path, inventorySkillFile))
	})
	return hex.EncodeToString(digest.Sum(nil))
}

func walkInventory(roots []inventoryRoot, assets string, visit func(inventoryCandidate)) bool {
	assetDir, _ := filepath.EvalSymlinks(assets)
	clipped := false
	for _, root := range roots {
		names := inventoryDirectoryNames(root.path)
		if len(names) > inventoryScanLimit {
			names, clipped = names[:inventoryScanLimit], true
		}
		slices.Sort(names)
		for _, name := range names {
			path := filepath.Join(root.path, name)
			info, err := os.Lstat(path)
			if err != nil {
				continue
			}
			candidate := inventoryCandidate{inventoryRoot{path, root.source}, name, path}
			if !info.IsDir() {
				if info.Mode()&os.ModeSymlink == 0 || assetDir == "" {
					continue
				}
				target, err := filepath.EvalSymlinks(path)
				if err != nil || !withinInventoryRoot(target, assetDir) {
					continue
				}
				if info, err := os.Stat(target); err != nil || !info.IsDir() {
					continue
				}
				candidate.source, candidate.readPath = inventorySource{Kind: "tmt"}, target
			}
			visit(candidate)
		}
	}
	return clipped
}

func inventoryDirectoryNames(path string) []string {
	root, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil
	}
	defer root.Close()
	if info, err := root.Stat(); err != nil || !info.IsDir() {
		return nil
	}
	entries, _ := root.Readdirnames(inventoryScanLimit + 1)
	return slices.DeleteFunc(entries, func(name string) bool { return !utf8.ValidString(name) })
}

func readInventoryEntry(candidate inventoryCandidate) (inventoryEntry, bool) {
	dir, err := sys.OpenReadOnlyNoFollow(candidate.readPath)
	if err != nil {
		return inventoryEntry{}, false
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, inventorySkillFile, os.O_RDONLY, 0)
	if err != nil {
		return inventoryEntry{}, false
	}
	defer file.Close()
	data, err := readInventoryFile(file, 64*1024)
	if err != nil {
		return inventoryEntry{}, false
	}
	decoded, _ := textunicode.UTF8.NewDecoder().Bytes(data)
	text, ok := strings.CutPrefix(string(decoded), "---\n")
	if !ok {
		text, ok = strings.CutPrefix(string(decoded), "---\r\n")
	}
	if !ok {
		return inventoryEntry{}, false
	}
	for pos := 0; ; {
		offset := strings.Index(text[pos:], "\n---")
		if offset == -1 {
			return inventoryEntry{}, false
		}
		end := pos + offset
		after := text[end+4:]
		if after == "" || strings.HasPrefix(after, "\n") || strings.HasPrefix(after, "\r\n") {
			text = text[:end]
			break
		}
		pos = end + 4
	}
	name := inventoryField(text, "name:")
	if name == "" {
		name = candidate.name
	}
	if !ValidOwnedName(name) {
		return inventoryEntry{}, false
	}
	if candidate.source.Plugin != "" {
		name = candidate.source.Plugin + ":" + name
	}
	description := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, inventoryField(text, "description:"))
	letters := []rune(strings.Join(strings.Fields(description), " "))
	return inventoryEntry{name, string(letters[:min(len(letters), 200)]), candidate.source}, true
}

func inventoryField(text, prefix string) string {
	for line := range strings.SplitSeq(text, "\n") {
		if field, ok := strings.CutPrefix(line, prefix); ok {
			return strings.Trim(strings.TrimSpace(field), "\x22'")
		}
	}
	return ""
}

// ValidOwnedName accepts one native skill name.
func ValidOwnedName(name string) bool {
	return len(name) > 0 && len(name) <= 64 && name[0] != '-' &&
		strings.IndexFunc(name, func(r rune) bool { return !('a' <= r && r <= 'z' || '0' <= r && r <= '9' || r == '-') }) == -1
}
