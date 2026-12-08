//go:build darwin || linux

package tmux

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ErrServerIdentityUnavailable means the server-ID read returned invalid metadata.
var ErrServerIdentityUnavailable = errors.New("invalid Go tmux server identity")

// EnsureServerID finds or initializes the Go server ID on an explicitly
// selected socket. Read-only callers use ProbeBinding instead.
func (c Client) EnsureServerID(ctx context.Context, socket string) (string, error) {
	// Native ensure_server_id_on (tmux/mod.rs:454-506): two first commands
	// on a server can both read no ID; the set-only-if-unset that loses
	// adopts the winner's ID after one valid readback.
	return c.ensureServerID(ctx, socket, nil, true)
}

// EnsureServerIDForPane initializes identity only inside the observed server
// and pane incarnation, with the native tmux start coordinates checked in
// the same command as the conditional write.
func (c Client) EnsureServerIDForPane(ctx context.Context, frozen PaneSnapshot) (string, error) {
	if frozen.Server.Host != "tmux" || frozen.Server.Socket != frozen.Pane.Server ||
		frozen.Server.PID == 0 || frozen.Server.StartTime == "" ||
		frozen.Process.PID == 0 || !validPane(frozen.Pane.PaneID) {
		return "", errDiscovery
	}
	return c.ensureServerID(ctx, frozen.Pane.Server, &frozen, false)
}

func (c Client) ensureServerID(ctx context.Context, socket string, frozen *PaneSnapshot, acceptConcurrent bool) (string, error) {
	read := func() (string, error) {
		value, err := c.run(ctx, socket, 128, nil, "show-options", "-s", "-q", "-v", ServerIDOption)
		return strings.TrimSuffix(value, "\n"), err
	}
	id, err := read()
	if err != nil {
		return "", err
	}
	if frozen != nil && frozen.Server.ID != "" && frozen.Server.ID != id {
		return "", errDiscovery
	}
	if id == "" {
		var raw [16]byte
		rand.Read(raw[:])
		raw[6] = raw[6]&0x0f | 0x40
		raw[8] = raw[8]&0x3f | 0x80
		id = fmt.Sprintf("%x-%x-%x-%x-%x", raw[:4], raw[4:6], raw[6:8], raw[8:10], raw[10:])
		set := []string{"set-option", "-s", "-o", ServerIDOption, id}
		if frozen != nil {
			pane := frozen.Pane.PaneID
			condition := andFormats(formatEqual("pane_id", pane),
				formatEqual("pane_pid", strconv.FormatUint(frozen.Process.PID, 10)),
				formatEqual("pid", strconv.FormatUint(frozen.Server.PID, 10)),
				formatEqual("start_time", frozen.Server.StartTime))
			set = []string{"if-shell", "-F", "-t", pane, condition, strings.Join(set, " "), "display-message -p TMT_GO_GUARD_CHANGED"}
		}
		if out, err := c.run(ctx, socket, 128, nil, set...); err != nil {
			// Native ensure_server_id_on reads back the winning ID only
			// after a completed set, excluding socket permission failures.
			var exit *commandExit
			if !acceptConcurrent || !errors.As(err, &exit) || exit.status < 1 || exit.status > 255 {
				return "", err
			}
			if path, ok := socketConnectDiagnosticPath(exit.diagnostic); ok && path == socket &&
				confirmSocketPermissionDenied(ctx, path) {
				return "", err
			}
		} else if strings.TrimSpace(out) == "TMT_GO_GUARD_CHANGED" {
			return "", errDiscovery
		}
		id, err = read()
		if err != nil {
			return "", err
		}
	}
	if !serverID(id) {
		return "", ErrServerIdentityUnavailable
	}
	return id, nil
}

// PublishBinding updates the exact pane's existing Go metadata or installs a
// new Go marker. A changed endpoint or foreign Go marker returns false.
func (c Client) PublishBinding(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
	return c.publishBinding(ctx, binding, identity, priorBindingMetadata{})
}

// LegacyBindingMarker reads the exact pre-UUID option. Its value is never
// routing authority.
func (c Client) LegacyBindingMarker(ctx context.Context, pane ports.PaneRef) (string, error) {
	if !validPane(pane.PaneID) {
		return "", errDiscovery
	}
	raw, err := c.readPaneMetadata(ctx, pane)
	if err != nil || len(raw) > 8192 || !isLegacyBindingMarker(paneMetadata(raw)) {
		return "", err
	}
	return raw, nil
}

// PublishBindingReplacingLegacy compares the exact legacy bytes inside tmux.
func (c Client) PublishBindingReplacingLegacy(ctx context.Context, binding core.Binding, identity core.Identity, expected string) (bool, error) {
	if expected == "" || len(expected) > 8192 {
		return false, nil
	}
	return c.publishBinding(ctx, binding, identity, priorBindingMetadata{legacy: expected})
}

// PublishBindingReplacingOrphan replaces only the observed marker. The
// binding coordinator checks durable ownership before granting this path.
func (c Client) PublishBindingReplacingOrphan(ctx context.Context, binding core.Binding, identity core.Identity, expected core.BindingMarker) (bool, error) {
	if expected.BindingID == "" || expected.ServerID != binding.Server.ID || expected.PanePID == 0 {
		return false, nil
	}
	return c.publishBinding(ctx, binding, identity, priorBindingMetadata{marker: &expected})
}

type priorBindingMetadata struct {
	legacy string
	marker *core.BindingMarker
}

func (c Client) publishBinding(ctx context.Context, binding core.Binding, identity core.Identity, prior priorBindingMetadata) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	document, raw, err := c.bindingDocumentForPublication(ctx, binding, identity, prior)
	if err != nil || document == nil {
		return false, err
	}
	marker := binding.Marker(identity)
	document["globalIdentity"], err = output.Marshal(map[string]any{
		"name": marker.Name, "canonicalName": marker.CanonicalName,
		"identityId": marker.IdentityID, "bindingId": marker.BindingID,
		"serverId": marker.ServerID, "panePid": marker.PanePID,
	})
	if err != nil {
		return false, err
	}
	return c.writeBindingDocument(ctx, binding, raw, document)
}

// ClearBinding removes the exact binding marker from Go pane metadata.
// It preserves other fields and returns false for a changed or absent marker.
func (c Client) ClearBinding(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	document, raw, err := c.bindingDocument(ctx, binding, identity)
	if err != nil || document == nil || bindingMarker(raw) == nil {
		return false, err
	}
	delete(document, "globalIdentity")
	if len(document) == 1 {
		document = nil
	}
	return c.writeBindingDocument(ctx, binding, raw, document)
}

func (c Client) bindingDocument(ctx context.Context, binding core.Binding, identity core.Identity) (map[string]json.RawMessage, string, error) {
	return c.bindingDocumentForPublication(ctx, binding, identity, priorBindingMetadata{})
}

func (c Client) bindingDocumentForPublication(ctx context.Context, binding core.Binding, identity core.Identity, prior priorBindingMetadata) (map[string]json.RawMessage, string, error) {
	name, err := core.ValidateExistingName(string(identity.Name))
	if err != nil || binding.ID == "" || identity.ID == "" || binding.IdentityID != identity.ID ||
		name.CanonicalName() != identity.CanonicalName || binding.PaneIncarnation == nil {
		return nil, "", errors.New("invalid tmux binding")
	}
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	current, err := c.ProbeBinding(ctx, pane)
	if err != nil {
		return nil, "", err
	}
	if current.State != core.EndpointProbeLive || current.Server != binding.Server || len(current.Panes) != 1 {
		return nil, "", nil
	}
	observed := current.Panes[0]
	if observed.PID != binding.PanePID || observed.Incarnation == nil || *observed.Incarnation != *binding.PaneIncarnation {
		return nil, "", nil
	}

	raw, err := c.readPaneMetadata(ctx, pane)
	if err != nil {
		return nil, "", err
	}
	if prior.legacy != "" {
		if raw != prior.legacy {
			return nil, "", nil
		}
		document := paneMetadata(raw)
		if !isLegacyBindingMarker(document) {
			return nil, "", nil
		}
		return document, raw, nil
	}
	document := map[string]json.RawMessage{"version": json.RawMessage("1")}
	if raw != "" {
		document = paneMetadata(raw)
		var version uint64
		if json.Unmarshal(document["version"], &version) != nil || version != 1 {
			return nil, "", errors.New("invalid existing Go pane metadata")
		}
		if prior.marker != nil {
			previous := bindingMarker(raw)
			if previous == nil || *previous != *prior.marker {
				return nil, "", nil
			}
			return document, raw, nil
		}
		if value := document["globalIdentity"]; len(value) != 0 && string(value) != "null" {
			previous := bindingMarker(raw)
			if previous == nil || previous.BindingID != binding.ID || previous.IdentityID != identity.ID ||
				previous.ServerID != binding.Server.ID || previous.PanePID != binding.PanePID {
				return nil, "", nil
			}
		}
	}
	if prior.marker != nil {
		return nil, "", nil
	}
	return document, raw, nil
}

func (c Client) readPaneMetadata(ctx context.Context, pane ports.PaneRef) (string, error) {
	raw, err := c.run(ctx, pane.Server, bindingOptionLimit, nil,
		"show-options", "-q", "-p", "-t", pane.PaneID, "-v", AgentOption)
	return strings.TrimSuffix(raw, "\n"), err
}

func isLegacyBindingMarker(document map[string]json.RawMessage) bool {
	var version uint64
	if json.Unmarshal(document["version"], &version) != nil || version != 1 {
		return false
	}
	marker := uniqueObject(document["globalIdentity"])
	if _, modern := marker["bindingId"]; modern {
		return false
	}
	for _, key := range []string{"name", "canonicalName"} {
		var value string
		if json.Unmarshal(marker[key], &value) != nil || value == "" {
			return false
		}
	}
	return true
}

func (c Client) writeBindingDocument(ctx context.Context, binding core.Binding, raw string, document map[string]json.RawMessage) (bool, error) {
	pane := ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID}
	option := "-p -t " + pane.PaneID + " " + AgentOption
	// Native tmux/binding.rs:183-190 words the two branches exactly so.
	command := "set-option -pu -t " + pane.PaneID + " " + AgentOption
	if document != nil {
		encoded, err := output.Marshal(document)
		if err != nil {
			return false, err
		}
		if len(encoded) > bindingOptionLimit {
			return false, errors.New("Go pane metadata exceeds its byte limit")
		}
		command = "set-option " + option + " " + tmuxCommandWord(encoded)
	}

	// Compare the host and raw option inside tmux's own command queue, so
	// a changed option cannot be overwritten between the read and mutation.
	const refused = "TMT_GO_BIND_REFUSED"
	out, err := c.run(ctx, pane.Server, 1024, nil, "if-shell", "-F", "-t", pane.PaneID,
		bindingCondition(binding, raw), command, "display-message -p "+refused)
	return err == nil && strings.TrimSpace(out) != refused, err
}

func bindingCondition(binding core.Binding, raw string) string {
	return andFormats(
		formatEqual("pane_id", binding.PaneID),
		formatEqual("pane_pid", strconv.FormatUint(binding.PanePID, 10)),
		formatEqual("pid", strconv.FormatUint(binding.Server.PID, 10)),
		formatEqual("start_time", binding.Server.StartTime),
		formatEqual(ServerIDOption, binding.Server.ID),
		formatEqual(AgentOption, raw),
	)
}

func andFormats(first string, rest ...string) string {
	for _, condition := range rest {
		first = "#{&&:" + first + "," + condition + "}"
	}
	return first
}

// tmux retains doubled hashes immediately before '[' for style rendering.
// Expand the hash as a character so a guard compares the literal bytes of
// style-bearing options and JSON markers instead.
var formatLiteral = strings.NewReplacer("#", "#{a:35}", ",", "#,", "}", "#}")

func formatEqual(key, value string) string {
	return "#{==:#{" + key + "}," + formatLiteral.Replace(value) + "}"
}

// tmux parses octal byte escapes inside double quotes. Encoding each byte
// keeps stored text out of its command syntax.
func tmuxCommandWord(value []byte) string {
	var quoted strings.Builder
	quoted.Grow(len(value)*4 + 2)
	quoted.WriteByte('"')
	for _, b := range value {
		quoted.WriteByte('\\')
		quoted.WriteByte('0' + b>>6)
		quoted.WriteByte('0' + (b>>3)&7)
		quoted.WriteByte('0' + b&7)
	}
	quoted.WriteByte('"')
	return quoted.String()
}
