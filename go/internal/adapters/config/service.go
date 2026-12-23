package config

import (
	"encoding/json"
	"fmt"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// ServiceMode reads only the global file: a workspace cannot decide whether a
// clock may start by itself. The default is auto. A value or a file that cannot
// be read is an error, so no clock starts on a guess.
func ServiceMode(root home.Root) (string, error) {
	path := filepath.Join(root.Dir, "config.json")
	if !filepath.IsAbs(root.Dir) || root.Config != path {
		return "", fmt.Errorf("the background clock requires a resolved configuration root")
	}
	doc, err := (Files{global: path}).Read(Global)
	if err != nil {
		return "", err
	}
	raw := doc.Get("service")
	if raw == nil {
		return "auto", nil
	}
	var settings Document
	if err := json.Unmarshal(raw, &settings); err != nil {
		return "", err
	}
	value := settings.Get("mode")
	if value == nil {
		return "auto", nil
	}
	var mode string
	if json.Unmarshal(value, &mode) != nil || mode != "auto" && mode != "manual" {
		return "", fmt.Errorf("Invalid configuration in %s (service.mode): must be 'auto' or 'manual'.", path)
	}
	return mode, nil
}
