//go:build darwin || linux

package codex

import (
	"bytes"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const modelsCacheLimit = 1024 * 1024

// LaunchModels follows native api/drivers.rs and drivers/codex/models.rs.
// It reads only the Codex cache's slug and visibility fields.
func LaunchModels() (models []string, fromProvider bool, err error) {
	cwd, err := sys.PhysicalWorkingDirectory()
	if err != nil {
		return nil, false, err
	}
	userHome, ok := os.LookupEnv("HOME")
	if !ok {
		account, err := user.LookupId(strconv.Itoa(os.Getuid()))
		if err != nil {
			return nil, false, err
		}
		userHome = account.HomeDir
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(userHome, ".codex")
	} else {
		codexHome = resolve(cwd, codexHome)
	}
	if models := readLaunchModels(filepath.Join(codexHome, "models_cache.json")); len(models) != 0 {
		return models, true, nil
	}
	return []string{
		"gpt-6.1-sol", "gpt-6-astra", "gpt-6.1-terra", "gpt-6-sol",
		"gpt-6-luna", "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna",
	}, false, nil
}

func readLaunchModels(path string) []string {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, modelsCacheLimit+1))
	if err != nil || len(data) > modelsCacheLimit {
		return nil
	}
	return listedLaunchModels(data)
}

func listedLaunchModels(data []byte) []string {
	var entries []jsontext.Value
	if !modelCacheFields(data, map[string]any{"models": &entries}, &entries) || entries == nil {
		return nil
	}
	var models []string
	seen := make(map[string]struct{})
	for _, entry := range entries {
		var slug, visibility *string
		if !modelCacheFields(entry, map[string]any{"slug": &slug, "visibility": &visibility}, &slug, &visibility) || slug == nil {
			return nil
		}
		if visibility == nil || *visibility != "list" || *slug == "" {
			continue
		}
		if _, duplicate := seen[*slug]; !duplicate {
			seen[*slug] = struct{}{}
			models = append(models, *slug)
		}
	}
	return models
}

// Native serde accepts objects or positional arrays. Objects ignore unknown
// fields, even if repeated, but reject a duplicate recognized field.
func modelCacheFields(data []byte, fields map[string]any, positional ...any) bool {
	decoder := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	start, err := decoder.ReadToken()
	if err != nil {
		return false
	}
	switch start.Kind() {
	case '{':
		for decoder.PeekKind() == '"' {
			key, err := decoder.ReadToken()
			if err != nil {
				return false
			}
			name := key.String()
			value, err := decoder.ReadValue()
			if err != nil {
				return false
			}
			if target, known := fields[name]; known {
				if target == nil || json.Unmarshal(value, target, jsontext.AllowDuplicateNames(true)) != nil {
					return false
				}
				fields[name] = nil
			}
		}
	case '[':
		for _, target := range positional {
			value, err := decoder.ReadValue()
			if err != nil || json.Unmarshal(value, target, jsontext.AllowDuplicateNames(true)) != nil {
				return false
			}
		}
		if decoder.PeekKind() != ']' {
			return false
		}
	default:
		return false
	}
	if _, err := decoder.ReadToken(); err != nil {
		return false
	}
	_, err = decoder.ReadToken()
	return err == io.EOF
}
