package digestcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

func (c coreClient) globalSettings(ctx context.Context, selected options, now func() time.Time, kick func() bool) (string, *operationError) {
	mode := selected.operands[0]
	edit := settings.GlobalEdit{Mode: mode}
	switching := mode == "on" || mode == "off"
	if !switching {
		var failure *operationError
		edit.Setter, failure = c.setter(ctx)
		if failure != nil {
			return "", failure
		}
	}
	path, failure := c.settingsPath(ctx)
	if failure != nil {
		return "", failure
	}
	if !switching {
		edit.AtMs = now().UnixMilli()
		if edit.AtMs < 0 || uint64(edit.AtMs) > settings.MaxMillis {
			return "", &operationError{"DIGEST_CLOCK_INVALID", "Invalid write timestamp"}
		}
	}
	edit.MaxWaitMs, edit.MaxCount = selected.autoCaps()
	config, writeFailure := settings.SaveGlobal(ctx, path, edit)
	if writeFailure != nil {
		return "", &operationError{writeFailure.Code, writeFailure.Message}
	}
	kicked := kick()
	if !switching {
		message := fmt.Sprintf("Saved the global digest default: %s (Digest is on)", showMode(config.Default))
		if !kicked {
			message += ". It is applied by the next tick"
		}
		if edit.Setter == "" {
			message += ". No caller identity was found, so no one is recorded as the setter; only --urgent and a person marked with tmt identity meta set user true pass the hold. Run it from the pane of the person who should reach members directly."
		}
		return message, nil
	}
	message := "Digest is off for everyone: messages are sent one by one. Member settings and the default are kept"
	if mode == "on" {
		message = fmt.Sprintf("Digest is on (default: %s). Member settings apply again", showMode(config.Default))
	}
	if kicked {
		return message + "; the change is applied now.", nil
	}
	return message + "; it is applied by the next tick.", nil
}

func showMode(mode string) string {
	if mode != "auto" && mode != "off" {
		return "every " + mode
	}
	return mode
}

func (c coreClient) settingsPath(ctx context.Context) (string, *operationError) {
	data, failure := c.capture(ctx, []string{"config", "show", "--json"}, nil)
	if failure != nil {
		return "", failure
	}
	var document struct {
		Paths struct {
			Global string `json:"global"`
		} `json:"paths"`
	}
	if json.Unmarshal(data, &document) != nil || !filepath.IsAbs(document.Paths.Global) ||
		filepath.Clean(document.Paths.Global) == string(filepath.Separator) {
		return "", &operationError{"CORE_RESPONSE_INVALID", "Core reported no absolute global configuration path"}
	}
	return filepath.Join(filepath.Dir(document.Paths.Global), "digest.toml"), nil
}

func (c coreClient) setter(ctx context.Context) (string, *operationError) {
	data, failure := c.capture(ctx, []string{"identity", "show", "--json"}, nil)
	if failure != nil {
		if failure.Code == "IDENTITY_REQUIRED" || failure.Code == "CALLER_IDENTITY_AMBIGUOUS" {
			return "", nil
		}
		return "", failure
	}
	var document struct {
		Identity struct {
			ID string `json:"id"`
		} `json:"identity"`
	}
	if json.Unmarshal(data, &document) != nil || !core.ValidUUID(document.Identity.ID) {
		return "", &operationError{"CORE_RESPONSE_INVALID", "Core returned no canonical setter UUID"}
	}
	return document.Identity.ID, nil
}

func (selected options) autoCaps() (wait, maximum *uint64) {
	if selected.has("max-wait") {
		ms, _ := settings.DurationMillis(selected.values["max-wait"])
		wait = &ms
	}
	if selected.has("max-count") {
		count, _ := strconv.ParseUint(selected.values["max-count"], 10, 64)
		maximum = &count
	}
	return wait, maximum
}
