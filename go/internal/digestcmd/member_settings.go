package digestcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest/settings"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

func (c coreClient) memberSettings(ctx context.Context, selected options, now func() time.Time) (string, *operationError) {
	id, name, failure := c.member(ctx, selected.operands[0])
	if failure != nil {
		return "", failure
	}
	setter, failure := c.setter(ctx)
	if failure != nil {
		return "", failure
	}
	path, failure := c.settingsPath(ctx)
	if failure != nil {
		return "", failure
	}
	stamp := now().UnixMilli()
	if stamp < 0 || uint64(stamp) > settings.MaxMillis {
		return "", &operationError{"DIGEST_CLOCK_INVALID", "Invalid write timestamp"}
	}
	wait, count := selected.autoCaps()
	config, effective, writeFailure := settings.SaveMember(ctx, path, settings.MemberEdit{
		Identity: id, Mode: selected.operands[1], Setter: setter, AtMs: stamp, MaxWaitMs: wait, MaxCount: count,
	})
	if writeFailure != nil {
		return "", &operationError{writeFailure.Code, writeFailure.Message}
	}
	var message string
	if selected.operands[1] == "default" {
		message = fmt.Sprintf("%s now uses the default digest: %s", name, showMode(effective))
	} else {
		message = fmt.Sprintf("Saved %s's digest: %s (member setting)", name, showMode(effective))
	}
	if effective != "auto" && effective != "off" {
		message += fmt.Sprintf(". Sends early once %d messages are held", config.FlushCount)
	}
	current, readFailure := settings.Load(path)
	if readFailure != nil {
		return "", &operationError{readFailure.Code, readFailure.Message}
	}
	if !current.Enabled {
		message += ". Digest is off for everyone, so this applies when it is turned on (tmt digest global on)"
	}
	return message, nil
}

func (c coreClient) member(ctx context.Context, name string) (string, string, *operationError) {
	data, failure := c.capture(ctx, []string{"identity", "ls", "--json"}, nil)
	if failure != nil {
		return "", "", failure
	}
	var document struct {
		Identities []json.RawMessage `json:"identities"`
	}
	if json.Unmarshal(data, &document) != nil || document.Identities == nil {
		return "", "", &operationError{"CORE_RESPONSE_INVALID", "Core returned no identities"}
	}
	for _, row := range document.Identities {
		var identity struct {
			ID   *string `json:"id"`
			Name *string `json:"name"`
		}
		_ = json.Unmarshal(row, &identity)
		if (identity.ID == nil || *identity.ID != name) && (identity.Name == nil || *identity.Name != name) {
			continue
		}
		if identity.ID == nil || !core.ValidUUID(*identity.ID) {
			return "", "", &operationError{"CORE_RESPONSE_INVALID", "Core returned no canonical identity UUID"}
		}
		if identity.Name == nil {
			return "", "", &operationError{"CORE_RESPONSE_INVALID", "Core returned no identity name"}
		}
		return *identity.ID, *identity.Name, nil
	}
	return "", "", &operationError{"NAME_NOT_FOUND", "Identity '" + name + "' was not found"}
}
