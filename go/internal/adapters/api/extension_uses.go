//go:build darwin || linux

package api

import (
	"encoding/json/jsontext"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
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
	// Native api.rs :810-811: the prefix the CLI uses without --prefix.
	prefix, err := install.DefaultInstallPrefix()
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
