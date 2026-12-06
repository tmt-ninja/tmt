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
	enabled, _, err := WorkspaceCapturePolicy(root)
	return enabled, err
}

// WorkspaceCapturePolicy supplies the same global settings to event and
// command-triggered capture.
func WorkspaceCapturePolicy(root home.Root) (enabled bool, intervalMs uint64, err error) {
	const defaultIntervalMs = 60_000
	path := filepath.Join(root.Dir, "config.json")
	if !filepath.IsAbs(root.Dir) || root.Config != path {
		return false, 0, fmt.Errorf("workspace capture requires a resolved configuration root")
	}
	doc, err := (Files{global: path}).Read(Global)
	if err != nil {
		return false, 0, err
	}
	if doc.Get("workspace") == nil {
		return true, defaultIntervalMs, nil
	}
	var settings Document
	if err := json.Unmarshal(doc.Get("workspace"), &settings); err != nil {
		return false, 0, err
	}
	intervalMs = defaultIntervalMs
	if raw := settings.Get("snapshotIntervalMs"); raw != nil {
		var interval any
		err := json.Unmarshal(raw, &interval)
		ms, numeric := interval.(float64)
		if err != nil || !numeric || ms < 0 || ms > math.MaxInt32 || math.Trunc(ms) != ms {
			return false, 0, fmt.Errorf("Invalid configuration in %s (workspace.snapshotIntervalMs): must be an integer from 0 to 2147483647.", path)
		}
		intervalMs = uint64(ms)
	}
	switch value := bytes.TrimSpace(settings.Get("snapshotEnabled")); {
	case len(value) == 0, bytes.Equal(value, []byte("true")):
		return true, intervalMs, nil
	case bytes.Equal(value, []byte("false")):
		return false, intervalMs, nil
	default:
		return false, 0, fmt.Errorf("Invalid configuration in %s (workspace.snapshotEnabled): must be true or false.", path)
	}
}
