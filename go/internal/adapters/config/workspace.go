package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// WorkspaceCaptureEnabled reads only the global capture policy. A workspace
// config cannot authorize capture or override the default.
func WorkspaceCaptureEnabled(root home.Root) (bool, error) {
	path := filepath.Join(root.Dir, "config.json")
	if !filepath.IsAbs(root.Dir) || root.Config != path {
		return false, fmt.Errorf("workspace capture requires a resolved configuration root")
	}
	doc, err := (Files{global: path}).Read(Global)
	if err != nil {
		return false, err
	}
	if doc["workspace"] == nil {
		return true, nil
	}
	var settings Document
	if err := json.Unmarshal(doc["workspace"], &settings); err != nil {
		return false, err
	}
	if raw := settings["snapshotIntervalMs"]; raw != nil {
		var interval any
		err := json.Unmarshal(raw, &interval)
		ms, numeric := interval.(float64)
		if err != nil || !numeric || ms < 0 || ms > math.MaxInt32 || math.Trunc(ms) != ms {
			return false, fmt.Errorf("Invalid configuration in %s (workspace.snapshotIntervalMs): must be an integer from 0 to 2147483647.", path)
		}
	}
	switch value := bytes.TrimSpace(settings["snapshotEnabled"]); {
	case len(value) == 0, bytes.Equal(value, []byte("true")):
		return true, nil
	case bytes.Equal(value, []byte("false")):
		return false, nil
	default:
		return false, fmt.Errorf("Invalid configuration in %s (workspace.snapshotEnabled): must be true or false.", path)
	}
}
