package operations

import (
	"context"
	"encoding/json/jsontext"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/coresettings"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const coreSettingTextBytes = 64

// coreSettingChange is one change that the owner browser asks for: the value
// that the person saw, and the new one. No new value means back to the default.
type coreSettingChange struct {
	key  string
	seen jsontext.Value
	to   *string
}

// coreSettings shows Core's settings or changes one of the closed list, through
// Core's own `tmt config`. Remote never opens the settings file. The contract is
// "Core settings" in contracts/remote-channel-v1.md.
func (o *Operations) coreSettings(ctx context.Context, permit *session.Permit) ([]byte, error) {
	if !permit.OwnerBrowser() {
		return nil, remoteprotocol.NewError("REMOTE_SCOPE_DENIED", "Core settings are for the owner's own browser.")
	}
	if len(permit.Message.Envelope().Payload) > managementInputBytes {
		return nil, invalid()
	}
	if permit.Message.Envelope().Operation == "core.settings.show" {
		return o.showCoreSettings(ctx, permit)
	}
	return o.setCoreSetting(ctx, permit)
}

type coreSettingsView struct {
	Groups   coresettings.Groups `json:"groups"`
	Writable []string            `json:"writable"`
	// ReadOnlyReason says why Writable is empty for a browser that is not the
	// chosen owner browser.
	ReadOnlyReason *string `json:"readOnlyReason"`
}

func (o *Operations) showCoreSettings(ctx context.Context, permit *session.Permit) ([]byte, error) {
	if parsed, ok := strict(permit.Message.Input, nil, nil); !ok || len(parsed.names) != 0 {
		return nil, invalid()
	}
	if err := permit.Revalidate(ctx); err != nil {
		return nil, err
	}
	groups, err := o.readCoreSettings(time.Now().Add(CoreCall))
	if err != nil {
		return nil, err
	}
	view := coreSettingsView{Groups: groups, Writable: []string{}}
	if _, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
		chosen, err := store.Administers(ctx, permit.Grant)
		if chosen {
			view.Writable = groups.WritableKeys()
		} else {
			view.ReadOnlyReason = new("local_cli_required")
		}
		return err
	}); err != nil {
		return nil, err
	}
	return permit.Response(ctx, view)
}

// setCoreSetting reads the setting again, compares it with what the person saw
// and lets Core write it, all while the designation and the grant are held. An
// outcome that cannot be proven is unknown: the browser reads, and sends nothing
// again.
func (o *Operations) setCoreSetting(ctx context.Context, permit *session.Permit) ([]byte, error) {
	change, ok := parseCoreSettingChange(permit.Message.Input)
	if !ok {
		return nil, invalid()
	}
	if !coresettings.Writable(change.key) {
		return nil, remoteprotocol.NewError("REMOTE_SCOPE_DENIED", "This Core setting is changed in the terminal.")
	}
	digest, err := remotestore.Intent(permit.Message)
	if err != nil {
		return nil, err
	}
	type outcome struct {
		State  string              `json:"state"`
		Reason string              `json:"reason,omitempty"`
		Groups coresettings.Groups `json:"groups,omitempty"`
	}
	attempted := false
	var result outcome
	if _, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
		var err error
		result, err = remotestore.CoreSettingFence(ctx, store, permit.Grant, permit.Message.Envelope().ID, digest[:], wallNow, func() outcome {
			deadline := time.Now().Add(CoreCall)
			groups, err := o.readCoreSettings(deadline)
			if err != nil || !o.retrySafe.Load() {
				return outcome{State: "refused", Reason: "core_unavailable"}
			}
			present, listed := groups.Setting(change.key)
			if !listed || present.Reason != "" {
				return outcome{State: "refused", Reason: "core_refused"}
			}
			if !sameScalar(present.Value, change.seen) {
				return outcome{State: "stale", Groups: groups}
			}
			argv := []string{"config", "rm", "--json", "--global", "--", change.key}
			if change.to != nil {
				argv = []string{"config", "set", "--json", "--global", "--", change.key, *change.to}
			}
			attempted = true
			_, err = o.coreCall(argv, deadline)
			switch code := errorCode(err); {
			case err == nil:
			case code == "ERROR":
				return outcome{State: "refused", Reason: "invalid_value"}
			case strings.HasPrefix(code, "REMOTE_"):
				return outcome{State: "unknown"}
			default:
				return outcome{State: "refused", Reason: "core_refused"}
			}
			groups, err = o.readCoreSettings(deadline)
			if err != nil {
				return outcome{State: "unknown"}
			}
			return outcome{State: "saved", Groups: groups}
		})
		return err
	}); err != nil {
		if !attempted {
			return nil, err
		}
		result = outcome{State: "unknown"}
	}
	return permit.Response(ctx, result)
}

func (o *Operations) readCoreSettings(deadline time.Time) (coresettings.Groups, error) {
	document, err := o.coreCall([]string{"config", "ls", "--json"}, deadline)
	if err != nil {
		return nil, coreFailure("Core did not list its settings.")
	}
	rows, _ := member(document, "groups")
	groups, ok := coresettings.Project(rows)
	if !ok {
		return nil, coreFailure("Core did not list its settings.")
	}
	return groups, nil
}

func (o *Operations) coreCall(argv []string, deadline time.Time) (jsontext.Value, error) {
	reply, err := o.core.call(argv, nil, o.stop, deadline, coresettings.CatalogBytes)
	if errorCode(err) == "REMOTE_CORE_UNCERTAIN" {
		o.retrySafe.Store(false)
	}
	return reply, err
}

func parseCoreSettingChange(input jsontext.Value) (coreSettingChange, bool) {
	parsed, ok := strict(input, []string{"key", "seen", "value"}, nil)
	if !ok {
		return coreSettingChange{}, false
	}
	key, keyOK := requiredText(parsed, "key")
	seen, _ := parsed.get("seen")
	value, _ := parsed.get("value")
	change := coreSettingChange{key: key, seen: seen}
	if _, ok := scalarArgument(seen); !keyOK || !ok {
		return change, false
	}
	if value.Kind() == 'n' {
		return change, true
	}
	argument, ok := scalarArgument(value)
	change.to = &argument
	return change, ok
}

// scalarArgument is a JSON value as `tmt config set` takes it: a switch, a whole
// number or one short line of text.
func scalarArgument(value jsontext.Value) (string, bool) {
	switch value.Kind() {
	case 't', 'f':
		return value.String(), true
	case '0':
		number, ok := unsigned(value)
		return strconv.FormatUint(number, 10), ok && number <= maxSafeInteger
	case '"':
		line, ok := text(value)
		return line, ok && line != "" && len(line) <= coreSettingTextBytes && !strings.ContainsFunc(line, unicode.IsControl)
	}
	return "", false
}

func sameScalar(a, b jsontext.Value) bool {
	left, leftOK := scalarArgument(a)
	right, rightOK := scalarArgument(b)
	return leftOK && rightOK && a.Kind() == b.Kind() && left == right
}
