// Package launchopts decodes the managed launch options a scripted provider
// fixture receives, as native's provider_launch.rs: every other argument is
// literal. Scripted peers do not execute the consumed hook configuration.
package launchopts

import (
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"
)

// Scripted drops a leading --no-daemon (with its optional absolute --add-dir
// root) and a trailing --settings <JSON object> or -c <TOML with hooks>,
// refusing a malformed one, and returns the literal arguments that remain.
func Scripted(args []string) ([]string, error) {
	if len(args) > 0 && args[0] == "--no-daemon" {
		args = args[1:]
		if len(args) > 0 && args[0] == "--add-dir" {
			if len(args) < 2 || !filepath.IsAbs(args[1]) {
				return nil, errors.New("managed Codex state root must be absolute")
			}
			args = args[2:]
		}
	}
	if len(args) < 2 {
		return args, nil
	}
	option, value := args[len(args)-2], args[len(args)-1]
	var config map[string]any
	switch option {
	case "--settings":
		if err := json.Unmarshal([]byte(value), &config); err != nil || config == nil {
			return nil, errors.New("session settings must be an object")
		}
	case "-c":
		if err := toml.Unmarshal([]byte(value), &config); err != nil {
			return nil, err
		}
		if _, ok := config["hooks"].(map[string]any); !ok {
			return nil, errors.New("session override must contain hooks")
		}
	default:
		return args, nil
	}
	return args[:len(args)-2], nil
}
