package remotecmd

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type fields map[string]jsontext.Value

func (f fields) text(k string) string { var v string; _ = json.Unmarshal(f[k], &v); return v }
func (f fields) object(k string) fields {
	var v fields
	if json.Unmarshal(f[k], &v) != nil {
		return nil
	}
	return v
}
func (f fields) boolean(k string) bool { return string(f[k]) == "true" || string(f[k]) == "false" }
func (f fields) number(k string) (uint64, bool) {
	var n uint64
	ok := f[k].Kind() == '0' && json.Unmarshal(f[k], &n) == nil
	return n, ok
}
func invalidMember() error {
	return inputError("Remote gave an answer that this command cannot read. Look at tmt remote members before you run it again.")
}

func (c command) memberRead() map[string]any {
	switch c.action {
	case "", "machines":
		limit := 50
		if c.has("limit") {
			limit, _ = strconv.Atoi(c.flags["limit"])
		}
		read := map[string]any{"view": "roster", "limit": limit, "cursor": nil}
		if c.has("cursor") {
			read["cursor"] = c.flags["cursor"]
		}
		if c.action == "machines" {
			read["view"] = "machines"
			read["reference"] = c.words[0]
		}
		return read
	case "undesignate":
		return map[string]any{"view": "designation"}
	default:
		if machineAction(c.action) {
			return map[string]any{"view": "resolveMachine", "clientId": c.words[0]}
		}
		return map[string]any{"view": "resolve", "reference": c.words[0]}
	}
}

func (c command) members(ctx context.Context) error {
	page := c.action == "" || c.action == "machines"

	read := c.memberRead()
	call := c.client.Members
	selected, err := call(ctx, "members.read", read)
	if err != nil {
		return err
	}
	// Only a missing listener on the initial read permits offline work. Keep
	// one lease across resolution and mutation. Never replay an ambiguous write.
	if selected == nil {
		store, err := remotestore.OpenServing(ctx, c.root)
		if err != nil {
			return remotestore.DoorError(err)
		}
		defer store.Close()
		if _, err := store.Machine(ctx); err != nil {
			return err
		}
		call = func(ctx context.Context, op string, input any) (map[string]jsontext.Value, error) {
			return control.OfflineMembers(ctx, store, op, input)
		}
		selected, err = call(ctx, "members.read", read)
		if err != nil {
			return err
		}
	}
	if page {
		return c.memberPage(selected)
	}
	op, request, member, err := c.mutation(selected)
	if err != nil {
		return err
	}
	answer, err := call(ctx, op, request)
	if err != nil {
		return err
	}
	if answer == nil {
		return remoteprotocol.NewError("REMOTE_NOT_RUNNING", "Remote stopped before the change. Read tmt remote members before running it again.")
	}
	if !c.verified(answer, member) {
		return remoteprotocol.NewError("REMOTE_MEMBER_UNCONFIRMED", "Could not verify the change answer. Read tmt remote members before running it again.")
	}
	return c.memberReceipt(answer)
}

func (c command) mutation(selected fields) (string, map[string]any, fields, error) {
	op := "members.mutate"
	action := strings.TrimSuffix(c.action, "-machine")
	input := map[string]any{"action": action}
	target := selected.object("target")
	member := target
	key := "target"
	if machineAction(c.action) {
		op = "members.machine.mutate"
		if c.action == "undesignate" {
			key = "expected"
			if string(selected["target"]) == "null" && !c.has("member-revision") && !c.has("grant-revision") {
				input[key] = nil
				return op, input, nil, nil
			}
		}
		member = target.object("member")
		if _, ok := target.number("grantRevision"); !ok || target.text("clientId") == "" || c.action != "undesignate" && target.text("clientId") != c.words[0] {
			return "", nil, nil, invalidMember()
		}
		if c.has("grant-revision") {
			target["grantRevision"] = jsontext.Value(c.flags["grant-revision"])
		}
	}
	if _, ok := member.number("memberRevision"); !ok || member.text("remoteId") == "" || member.text("memberId") == "" {
		return "", nil, nil, invalidMember()
	}
	if c.has("member-revision") {
		member["memberRevision"] = jsontext.Value(c.flags["member-revision"])
	}
	if machineAction(c.action) {
		raw, err := json.Marshal(member)
		if err != nil {
			return "", nil, nil, err
		}
		target["member"] = raw
	}
	input[key] = target
	switch action {
	case "rename":
		input["name"] = c.words[1]
	case "sending":
		input["enabled"] = c.words[1] == "on"
	}
	return op, input, member, nil
}

func (c command) verified(a, member fields) bool {
	if a.text("state") != "committed" || !a.boolean("changed") {
		return false
	}
	switch c.action {
	case "designate":
		return a.text("designatedClientId") == c.words[0]
	case "undesignate":
		return string(a["designatedClientId"]) == "null"
	case "rename-machine", "remove-machine":
		m := a.object("machine")
		_, ok := m.number("revision")
		if !ok || m.text("clientId") != c.words[0] || !m.boolean("revoked") {
			return false
		}
		if c.action == "remove-machine" {
			return string(m["revoked"]) == "true"
		}
		return m["name"].Kind() == '"' && m.text("name") == c.words[1]
	}
	p := a.object("member")
	rev, ok := p.number("revision")
	want, _ := member.number("memberRevision")
	if !ok || rev < want || !a.boolean("alreadyRevoked") || p.text("remoteId") != member.text("remoteId") || p.text("memberId") != member.text("memberId") {
		return false
	}
	switch c.action {
	case "rename":
		return p["displayName"].Kind() == '"' && p.text("displayName") == c.words[1]
	case "sending":
		return string(p["sendingEnabled"]) == strconv.FormatBool(c.words[1] == "on")
	default:
		_, ok := p.number("revokedAtMs")
		return ok
	}
}

func field(label, value string) clistyle.DetailField {
	return clistyle.DetailField{Label: label, Value: value}
}

func (c command) memberReceipt(a fields) error {
	if c.json {
		return writeJSON(c.out, a)
	}
	change := "unchanged"
	if string(a["changed"]) == "true" {
		change = "updated"
	}
	if machineAction(c.action) {
		title := "Machine management " + change
		if c.action == "designate" || c.action == "undesignate" {
			browser := a.text("designatedClientId")
			if browser == "" {
				browser = "None"
			}
			return c.detail(title, field("browser", browser))
		}
		m := a.object("machine")
		return c.detail(title, field("name", m.text("name")), field("client", m.text("clientId")), field("revision", string(m["revision"])))
	}
	if string(a["alreadyRevoked"]) == "true" {
		change = "already revoked"
	}
	m := a.object("member")
	return c.detail("Member "+change, field("name", m.text("displayName")), field("member", m.text("memberId")), field("revision", string(m["revision"])))
}

func (c command) memberPage(a fields) error {
	if c.json {
		return writeJSON(c.out, a)
	}
	key, name, id, policy := "members", "displayName", "memberId", "sendingEnabled"
	if c.action == "machines" {
		key, name, id, policy = "machines", "name", "clientId", "sendingScope"
	}
	var rows []fields
	if a[key].Kind() != '[' || json.Unmarshal(a[key], &rows) != nil {
		return invalidMember()
	}
	slices.SortStableFunc(rows, func(x, y fields) int { return strings.Compare(x.text(name), y.text(name)) })
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnDetail, clistyle.ColumnFixed, clistyle.ColumnDetail)
	for _, row := range rows {
		sending, state := "Sending off", "Active"
		if string(row[policy]) == "true" {
			sending = "Sending on"
		}
		if c.action == "machines" {
			if string(row["revoked"]) == "true" {
				state = "Revoked"
			} else if string(row["grantLive"]) == "false" {
				state = "Inactive"
			}
		} else if row["revokedAtMs"].Kind() == '0' {
			state = "Revoked"
		}
		table.AddRow(clistyle.Cell{Text: row.text(name)}, clistyle.Cell{Text: row.text(id)}, clistyle.Cell{Text: sending}, clistyle.Cell{Text: state})
	}
	count := len(rows)
	if err := clistyle.WriteList(c.out, c.terminal(), []clistyle.ListSection{{Title: strings.ToUpper(key), Count: &count, Rows: table}}); err != nil {
		return err
	}
	if a["nextCursor"].Kind() == '"' {
		return c.detail("Next page", field("cursor", a.text("nextCursor")))
	}
	return nil
}
