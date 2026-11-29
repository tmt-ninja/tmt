//go:build darwin || linux

package skills

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const inventoryIndexLimit = 1024 * 1024

func inventoryRoots(global string, driver *string, directory string) ([]inventoryRoot, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", err
	}
	cwd, err := sys.PhysicalWorkingDirectory()
	if err != nil {
		return nil, "", err
	}
	if driver == nil {
		return inventoryPublished(global), "", nil
	}
	switch *driver {
	case "claude":
		config := inventoryProviderHome(cwd, home, "CLAUDE_CONFIG_DIR", ".claude")
		roots := []inventoryRoot{{filepath.Join(config, "skills"), inventorySource{Kind: "user"}}}
		roots = append(roots, inventoryPlugins(config, cwd)...)
		if filepath.IsAbs(directory) {
			roots = append(roots, inventoryRoot{filepath.Join(directory, ".claude", "skills"), inventorySource{Kind: "project"}})
		}
		return roots, "/", nil
	case "codex":
		shared := filepath.Join(home, ".agents", "skills")
		own := filepath.Join(inventoryProviderHome(cwd, home, "CODEX_HOME", ".codex"), "skills")
		roots := []inventoryRoot{{shared, inventorySource{Kind: "user"}}}
		if own != shared {
			roots = append(roots, inventoryRoot{own, inventorySource{Kind: "user"}})
		}
		if filepath.IsAbs(directory) {
			roots = append(roots, inventoryRoot{filepath.Join(directory, ".agents", "skills"), inventorySource{Kind: "project"}})
		}
		return roots, "$", nil
	default:
		return inventoryPublished(global), "", nil
	}
}

func inventoryProviderHome(cwd, home, env, fallback string) string {
	value := os.Getenv(env)
	if value == "" {
		return filepath.Join(home, fallback)
	}
	if filepath.IsAbs(value) {
		return filepath.Clean(value)
	}
	return filepath.Join(cwd, value)
}

func inventoryPlugins(config, cwd string) []inventoryRoot {
	plugins, err := filepath.EvalSymlinks(filepath.Join(config, "plugins"))
	if err != nil {
		return nil
	}
	data, err := readInventoryIndex(filepath.Join(config, "plugins", "installed_plugins.json"))
	if err != nil {
		return nil
	}
	var index struct {
		Plugins map[string]jsontext.Value `json:"plugins"`
	}
	if json.Unmarshal(data, &index) != nil || index.Plugins == nil {
		return nil
	}
	keys := make([]string, 0, len(index.Plugins))
	for key := range index.Plugins {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	var roots []inventoryRoot
	for _, key := range keys {
		raw := index.Plugins[key]
		var installs []jsontext.Value
		if raw.Kind() != '[' || json.Unmarshal(raw, &installs) != nil {
			return nil
		}
		plugin, _, _ := strings.Cut(key, "@")
		for _, raw := range installs {
			var install struct {
				Path *string `json:"installPath"`
			}
			if raw.Kind() != '{' || json.Unmarshal(raw, &install) != nil {
				return nil
			}
			if !validInventoryName(plugin) || install.Path == nil || *install.Path == "" {
				continue
			}
			path := *install.Path
			if !filepath.IsAbs(path) {
				// Resolve symlinks before interpreting a subsequent parent component.
				path = cwd + string(filepath.Separator) + path
			}
			target, err := filepath.EvalSymlinks(path)
			if err == nil && withinInventoryRoot(target, plugins) {
				roots = append(roots, inventoryRoot{filepath.Join(target, "skills"), inventorySource{Kind: "plugin", Plugin: plugin}})
			}
		}
	}
	return roots
}

func inventoryPublished(global string) []inventoryRoot {
	global, err := filepath.EvalSymlinks(global)
	if err != nil {
		return nil
	}
	generation, _, err := bundledGeneration()
	if err != nil {
		return nil
	}
	store := filepath.Join(global, assets)
	paths := []string{filepath.Join(store, generation)}
	data, err := readInventoryIndex(filepath.Join(global, "skill-owners.json"))
	if err == nil {
		owned, ok := inventoryOwnerPaths(store, data)
		if !ok {
			return nil
		}
		paths = append(paths, owned...)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	slices.Sort(paths)
	paths = slices.Compact(paths)
	roots := make([]inventoryRoot, 0, len(paths))
	for _, path := range paths {
		roots = append(roots, inventoryRoot{path, inventorySource{Kind: "tmt"}})
	}
	return roots
}

func inventoryOwnerPaths(store string, data []byte) ([]string, bool) {
	var doc struct {
		Version uint32 `json:"version"`
		Skills  map[string]struct {
			Owner   string                    `json:"owner"`
			Digest  string                    `json:"digest"`
			Targets []string                  `json:"targets"`
			Extra   map[string]jsontext.Value `json:",unknown"`
		} `json:"skills"`
	}
	if json.Unmarshal(data, &doc, json.RejectUnknownMembers(true)) != nil || doc.Version != 1 || doc.Skills == nil {
		return nil, false
	}
	paths := make([]string, 0, len(doc.Skills))
	for name, record := range doc.Skills {
		owner, digest := record.Owner, record.Digest
		if !validInventoryName(name) || !validInventoryName(owner) || len(owner) > 32 || owner[0] < 'a' ||
			owner == "core" || len(digest) != 64 || filepath.Base(digest) != digest ||
			record.Targets == nil || slices.ContainsFunc(record.Targets, func(path string) bool { return !filepath.IsAbs(path) }) {
			return nil, false
		}
		paths = append(paths, filepath.Join(store, "owners", owner, digest))
	}
	return paths, true
}

func withinInventoryRoot(path, root string) bool {
	relative, err := filepath.Rel(root, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func readInventoryIndex(path string) ([]byte, error) {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := readInventoryFile(file, inventoryIndexLimit+1)
	if len(data) > inventoryIndexLimit {
		return nil, errors.New("skill inventory index exceeds its bound")
	}
	return data, err
}

func readInventoryFile(file *os.File, limit int64) ([]byte, error) {
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("skill inventory requires a regular file")
	}
	return io.ReadAll(io.LimitReader(file, limit))
}
