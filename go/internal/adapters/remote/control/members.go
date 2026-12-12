package control

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
)

func (s *Server) page(ctx context.Context, op string, d document) (any, error) {
	in := remotestore.ManagementInput{Operation: "remote." + op}
	if op == "members.machines" {
		in.MemberID = d.text("memberId")
		if in.MemberID == "" || !d.only("memberId", "cursor", "limit") {
			return nil, invalid()
		}
	} else if !d.only("cursor", "limit") {
		return nil, invalid()
	}
	if json.Unmarshal(d["cursor"], &in.Cursor) != nil || json.Unmarshal(d["limit"], &in.Limit) != nil || in.Limit < 1 || in.Limit > remotestore.ManagementPageLimit {
		return nil, invalid()
	}
	return s.cfg.Devices.LocalRead(ctx, in)
}
func memberTarget(m remotestore.MemberTarget) row {
	return row{"remoteId": m.RemoteID, "memberId": m.MemberID, "memberRevision": m.MemberRevision}
}
func machineTarget(m remotestore.MachineTarget) row {
	return row{"member": memberTarget(m.MemberTarget), "clientId": m.ClientID, "grantRevision": m.GrantRevision}
}

func (s *Server) readMember(ctx context.Context, in document) (any, error) {
	view := in.text("view")
	if view == "roster" || view == "machines" {
		delete(in, "view")
		if in["cursor"] == nil {
			in["cursor"] = jsontext.Value("null")
		}
		if view == "roster" {
			return s.page(ctx, "members.list", in)
		}
		if !in.only("reference", "cursor", "limit") || in["reference"].Kind() != '"' {
			return nil, invalid()
		}
		var person remotestore.Member
		err := s.cfg.Sessions.WithStoreOnly(func(store *remotestore.Store) error {
			var err error
			person, err = store.ResolveMember(ctx, in.text("reference"))
			return err
		})
		if err != nil {
			return nil, err
		}
		delete(in, "reference")
		in["memberId"], err = json.Marshal(person.MemberID)
		if err != nil {
			return nil, err
		}
		return s.page(ctx, "members.machines", in)
	}
	var result row
	err := s.cfg.Sessions.WithStoreOnly(func(store *remotestore.Store) error {
		switch {
		case view == "resolve" && in.only("view", "reference") && in["reference"].Kind() == '"':
			m, err := store.ResolveMember(ctx, in.text("reference"))
			if err != nil {
				return err
			}
			result = row{"target": memberTarget(m.Target()), "member": m.Person()}
		case view == "resolveMachine" && in.only("view", "clientId") && in["clientId"].Kind() == '"':
			m, err := store.ResolveMachine(ctx, in.text("clientId"))
			if err != nil {
				return err
			}
			result = row{"target": machineTarget(m)}
		case view == "designation" && in.only("view"):
			m, err := store.DesignatedMachine(ctx)
			if err != nil {
				return err
			}
			result = row{"target": nil}
			if m != nil {
				result["target"] = machineTarget(*m)
			}
		default:
			return invalid()
		}
		return nil
	})
	return result, err
}

func decodeMember(raw jsontext.Value) (remotestore.MemberTarget, error) {
	var d document
	var m remotestore.MemberTarget
	if json.Unmarshal(raw, &d) != nil || !d.only("remoteId", "memberId", "memberRevision") || d["remoteId"].Kind() != '"' || d["memberId"].Kind() != '"' || d["memberRevision"].Kind() != '0' || json.Unmarshal(d["memberRevision"], &m.MemberRevision) != nil {
		return m, invalid()
	}
	m.RemoteID, m.MemberID = d.text("remoteId"), d.text("memberId")
	return m, nil
}
func decodeMachine(raw jsontext.Value) (remotestore.MachineTarget, error) {
	var d document
	var m remotestore.MachineTarget
	if json.Unmarshal(raw, &d) != nil || !d.only("member", "clientId", "grantRevision") || d["clientId"].Kind() != '"' || d["grantRevision"].Kind() != '0' || json.Unmarshal(d["grantRevision"], &m.GrantRevision) != nil {
		return m, invalid()
	}
	m.ClientID = d.text("clientId")
	var err error
	m.MemberTarget, err = decodeMember(d["member"])
	return m, err
}
func (s *Server) member(ctx context.Context, op string, in document) (any, error) {
	if op == "members.read" {
		return s.readMember(ctx, in)
	}
	action := in.text("action")
	machine := op == "members.machine.mutate"
	target := in["target"]
	switch action {
	case "rename":
		if !in.only("action", "name", "target") || in["name"].Kind() != '"' {
			return nil, invalid()
		}
	case "sending":
		if machine || !in.only("action", "enabled", "target") || string(in["enabled"]) != "true" && string(in["enabled"]) != "false" {
			return nil, invalid()
		}
	case "revoke":
		if machine || !in.only("action", "target") {
			return nil, invalid()
		}
	case "remove", "designate":
		if !machine || !in.only("action", "target") {
			return nil, invalid()
		}
	case "undesignate":
		if !machine || !in.only("action") && !in.only("action", "expected") {
			return nil, invalid()
		}
		target = in["expected"]
	default:
		return nil, invalid()
	}
	if !machine {
		m, err := decodeMember(target)
		if err != nil {
			return nil, err
		}
		return s.cfg.Devices.Terminal(ctx, func(store *remotestore.Store) (remotestore.Change, error) {
			return store.TerminalMember(ctx, m, action, in.text("name"), string(in["enabled"]) == "true")
		})
	}
	var m remotestore.MachineTarget
	if action != "undesignate" || target != nil && target.Kind() != 'n' {
		var err error
		m, err = decodeMachine(target)
		if err != nil {
			return nil, err
		}
		if m == (remotestore.MachineTarget{}) {
			return nil, invalid()
		}
	}
	return s.cfg.Devices.Terminal(ctx, func(store *remotestore.Store) (remotestore.Change, error) {
		return store.TerminalMachine(ctx, m, action, in.text("name"), s.cfg.Origin)
	})
}
