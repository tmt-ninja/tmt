//go:build darwin || linux

package api

import (
	"encoding/json/jsontext"
	"errors"
	"os/user"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const extensionUses = "extensions.uses"

func respondExtensionUses(raw jsontext.Value) (any, *Fault) {
	var input struct {
		Extension string `json:"extension"`
		Feature   string `json:"feature"`
	}
	if !decodeObject(raw, &input) || !install.ValidExtensionUse(input.Extension, input.Feature) {
		return nil, invalid()
	}
	home, present := invoke.LookupEnv("HOME")
	if !present {
		account, err := user.Current()
		if err != nil || account.HomeDir == "" {
			return nil, unavailable()
		}
		home = account.HomeDir
	}
	prefix, err := filepath.Abs(filepath.Join(home, ".local"))
	if err != nil {
		return nil, unavailable()
	}
	status, err := install.CheckExtensionUse(prefix, input.Extension, input.Feature)
	var undeclared *install.ExtensionUseUndeclared
	if errors.As(err, &undeclared) {
		return nil, &Fault{Code: "EXTENSION_USE_UNDECLARED", Message: undeclared.Message}
	}
	if err != nil {
		return nil, unavailable()
	}
	return status, nil
}
