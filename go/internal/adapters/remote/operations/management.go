package operations

import (
	"context"
	"encoding/hex"
	"encoding/json/jsontext"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const managementInputBytes = 1024

func managementInput(message remoteprotocol.SignedMessage) (remotestore.ManagementInput, error) {
	e := message.Envelope()
	in := remotestore.ManagementInput{Operation: e.Operation}
	if len(e.Payload) > managementInputBytes {
		return in, invalid()
	}
	var keys []string
	switch e.Operation {
	case "remote.settings.show", "remote.devices.remove-others.preview", "remote.members.summary":
	case "remote.devices.list", "remote.members.list":
		keys = []string{"cursor", "limit"}
	case "remote.members.machines":
		keys = []string{"cursor", "limit", "memberId"}
	case "remote.management.operation":
		keys = []string{"operationId"}
	case "remote.settings.set":
		keys = []string{"operationId", "setting", "value"}
	case "remote.name.set":
		keys = []string{"operationId", "remoteId", "name"}
	case "remote.devices.remove-others":
		keys = []string{"operationId", "fingerprint"}
	case "remote.devices.rename", "remote.devices.talk", "remote.devices.revoke":
		keys = []string{"operationId", "clientId"}
		if e.Operation == "remote.devices.talk" {
			keys = append(keys, "enabled")
		}
		if e.Operation == "remote.devices.rename" {
			keys = append(keys, "name")
		}
	case "remote.members.rename", "remote.members.sending", "remote.members.revoke":
		keys = []string{"operationId", "remoteId", "memberId", "memberRevision"}
		if e.Operation == "remote.members.sending" {
			keys = append(keys, "enabled")
		}
		if e.Operation == "remote.members.rename" {
			keys = append(keys, "name")
		}
	default:
		return in, invalid()
	}
	parsed, ok := strict(message.Input, keys, nil)
	if !ok {
		return in, invalid()
	}
	for _, key := range keys {
		value, _ := parsed.get(key)
		str, _ := text(value)
		switch key {
		case "cursor":
			in.Cursor, ok = optionalText(parsed, key)
		case "limit":
			n, valid := unsigned(value)
			ok = valid && n >= 1 && n <= remotestore.ManagementPageLimit
			in.Limit = int(n)
		case "operationId":
			in.ID = str
			ok = remoteprotocol.CoreID(str) && (e.Operation == "remote.management.operation" || str == e.ID)
		case "clientId":
			in.ClientID = str
			ok = remoteprotocol.CoreID(str)
		case "remoteId":
			in.RemoteID = str
			ok = remoteprotocol.CoreID(str)
		case "memberId":
			in.MemberID = str
			ok = str != ""
		case "memberRevision":
			in.MemberRevision, ok = unsigned(value)
			ok = ok && in.MemberRevision > 0 && in.MemberRevision <= maxSafeInteger
		case "enabled":
			in.Enabled = value.Kind() == 't'
			ok = in.Enabled || value.Kind() == 'f'
		case "name":
			in.Name = str
			ok = remoteprotocol.ValidDeviceName(str)
		case "fingerprint":
			_, err := hex.DecodeString(str)
			in.Fingerprint = str
			ok = len(str) == 64 && err == nil && strings.ToLower(str) == str
		case "setting":
			in.Setting = str
		case "value":
			in.Value = value
		}
		if !ok {
			return in, invalid()
		}
	}
	switch in.Operation {
	case "remote.name.set":
		in.Setting = "remoteName"
		in.Value = raw(in.Name)
	case "remote.settings.set":
		switch in.Setting {
		case "open":
			if in.Value.Kind() != 't' && in.Value.Kind() != 'f' {
				return in, invalid()
			}
		case "sessions-per-device":
			in.Setting = "sessionsPerDevice"
			if in.Value.Kind() != 'n' {
				decimal, ok := text(in.Value)
				n, err := strconv.ParseUint(decimal, 10, 64)
				if !ok || err != nil || n == 0 || strconv.FormatUint(n, 10) != decimal {
					return in, invalid()
				}
				in.Value = jsontext.Value(decimal)
			}
		default:
			return in, invalid()
		}
	}
	return in, nil
}

func (d *Devices) Append(ctx context.Context, p *session.Permit) ([]byte, error) {
	if !p.OwnerBrowser() {
		return nil, invalid()
	}
	in, err := managementInput(p.Message)
	if err != nil {
		return nil, err
	}
	op, ok := remoteprotocol.LookupOperation(in.Operation)
	if !ok {
		return nil, invalid()
	}
	if op.Class == remoteprotocol.ClassRead {
		var view remotestore.ManagementView
		_, err = p.WithStore(ctx, func(s *remotestore.Store) error {
			var err error
			view, err = s.ManagementRead(ctx, &p.Grant, in)
			return err
		})
		if err != nil {
			return nil, err
		}
		if err := d.activity(&view); err != nil {
			return nil, err
		}
		_, err = p.WithStore(ctx, func(s *remotestore.Store) error { return s.ValidateView(ctx, &p.Grant, view) })
		if err != nil {
			return nil, err
		}
		return p.Response(ctx, view.Result)
	}
	in.Digest, err = remotestore.Intent(p.Message)
	if err != nil {
		return nil, err
	}
	var prior map[string]any
	var effect func(*remotestore.Store) (remotestore.Change, error)
	_, err = p.WithStore(ctx, func(s *remotestore.Store) error {
		var err error
		prior, effect, err = s.BeginManagement(ctx, p.Grant, in)
		return err
	})
	if err != nil {
		return nil, err
	}
	if prior != nil {
		return p.Response(ctx, prior)
	}
	var change remotestore.Change
	_, err = p.WithStore(ctx, func(s *remotestore.Store) error {
		var err error
		change, err = effect(s)
		return err
	})
	if err != nil {
		return p.Response(ctx, remotestore.UnknownManagement(in.ID))
	}
	d.committed(ctx, change)
	return p.Response(ctx, change.Result)
}
