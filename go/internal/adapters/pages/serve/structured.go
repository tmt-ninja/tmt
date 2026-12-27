package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func attribute(edit object, writer string) {
	edit["attribution"] = object{"writerId": writer, "timeMs": json.Number(number(uint64(time.Now().UnixMilli())))}
}

// parseFrame has already rejected duplicate keys and unknown frame fields.
// Retain integer literals for the same schema checks as local block batches.
func structuredEdit(f frame) (colabdecoder.ContentEdit, error) {
	var invalid colabdecoder.ContentEdit
	raw := f.Body
	if f.Type == "blocks" {
		raw = f.Ops
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	if err := d.Decode(&value); err != nil {
		return invalid, colabstore.ErrInvalid
	}
	body, _ := value.(object)
	if f.Type != "blocks" && body == nil {
		return invalid, colabstore.ErrInvalid
	}
	kind, action := "", f.Action
	switch f.Type {
	case "blocks":
		ops, ok := value.([]any)
		if !ok || (len(ops) == 0 && f.Attachments == nil) || len(ops) > 256 {
			return invalid, colabstore.ErrInvalid
		}
		kind, action, body = "blocks", "block.batch", object{"ops": ops}
		if f.Attachments != nil {
			body["attachments"] = f.Attachments
		}
	case "metadata":
		if len(f.Expected) == 0 || len(f.Expected) > 128 {
			return invalid, colabstore.ErrInvalid
		}
		for _, b := range f.Expected {
			if b < 0x21 || b > 0x7e {
				return invalid, colabstore.ErrInvalid
			}
		}
		switch action {
		case "page.resource":
			if body["op"] == "agentUpdate" {
				return invalid, colabstore.ErrInvalid
			}
			kind = "resources"
		case "html.checkbox":
			input, ok := body["input"].(json.Number)
			_, boolean := body["checked"].(bool)
			index, err := input.Int64()
			if !ok || err != nil || index < 0 || index >= (2<<20)/6 || !boolean || len(body) != 2 {
				return invalid, colabstore.ErrInvalid
			}
			kind = "checkbox"
		case "page.title":
			kind = "title"
		case "page.icon":
			kind = "icon"
		case "page.state":
			kind = "pagestate"
		case "page.set":
			// Only Core can resolve owner selectors. The agent binding is CLI-only.
			if _, agent := body["agent"]; agent || body["owner"] != nil && !validSelector(body["owner"]) {
				return invalid, colabstore.ErrInvalid
			}
			kind = "workfields"
		case "page.convert", "page.revert":
			if len(body) != 0 {
				return invalid, colabstore.ErrInvalid
			}
			if action == "page.convert" {
				body["convertedAt"] = json.Number(number(uint64(time.Now().UnixMilli())))
			}
			kind = "conversion"
		case "template.clear":
			if len(body) != 0 {
				return invalid, colabstore.ErrInvalid
			}
			kind = "template"
		case "template.set":
			_, named := body["name"].(string)
			description, described := body["description"]
			_, words := description.(string)
			if !named || described != words || described && len(body) != 2 || !described && len(body) != 1 {
				return invalid, colabstore.ErrInvalid
			}
			kind = "template"
		case "question.agent":
			_, selected := body["selector"]
			if body["id"] == nil || (selected && (!validSelector(body["selector"]) || len(body) != 2)) || (!selected && len(body) != 1) {
				return invalid, colabstore.ErrInvalid
			}
			kind = "questions"
		case "question.handle", "question.reopen":
			kind = "questions"
		default:
			return invalid, colabstore.ErrInvalid
		}
	case "work":
		switch action {
		case "summary.set", "summary.clear", "subpage.create", "subpage.createBatch", "subpage.detach", "subpage.move", "subpage.attach":
		default:
			return invalid, colabstore.ErrInvalid
		}
		kind = "work"
	default:
		return invalid, colabstore.ErrInvalid
	}
	return colabdecoder.ContentEdit{Structured: object{"kind": kind, "action": action, "body": body}}, nil
}

var ErrIdentityUnknown = errors.New("COLAB_IDENTITY_UNKNOWN")
var ErrIdentityUnverified = errors.New("COLAB_IDENTITY_UNVERIFIED")

func validSelector(value any) bool {
	s, ok := value.(string)
	return ok && s != "" && len(s) <= 256 && strings.TrimSpace(s) == s && !strings.ContainsFunc(s, unicode.IsControl)
}

// LookupIdentity requires a positive Core observation. Only the local CLI
// can choose a fallback for an unavailable directory.
func LookupIdentity(core, selector string, stop func() bool) (object, error) {
	if selector == "" {
		return nil, ErrIdentityUnverified
	}
	id, name, err := observeIdentity(core, selector, stop)
	if err != nil {
		return nil, err
	}
	if id == "" || colabmodel.ValidCoreID(selector) && selector != id {
		return nil, ErrIdentityUnverified
	}
	return object{"id": id, "name": name}, nil
}

// errNoCaller is Core's answer that this command runs in no agent's pane.
var errNoCaller = errors.New("no agent runs this command")

// identityWait covers the several programs Core starts to check a pane. On a
// busy machine they take longer than a second (#8836).
const identityWait = 5 * time.Second

func observeIdentity(core, selector string, stop func() bool) (string, string, error) {
	args := []string{"identity", "show", "--json"}
	if selector != "" {
		args = append(args, "--", selector)
	}
	out, failure := invoke.Run(invoke.Request{Program: core, Args: args, Deadline: time.Now().Add(identityWait), MaxStreamBytes: 64 << 10}, stop)
	var result struct {
		Identity struct{ ID, Name string }
		Error    struct{ Code string }
	}
	if failure == nil && json.Unmarshal(out.Stdout, &result) == nil {
		if out.Status.Success() {
			id, name := result.Identity.ID, result.Identity.Name
			if !colabmodel.ValidCoreID(id) {
				id = ""
			}
			if name != "" && len(name) <= 128 && !strings.ContainsFunc(name, unicode.IsControl) {
				return id, name, nil
			}
		} else if result.Error.Code == "NAME_NOT_FOUND" || result.Error.Code == "IDENTITY_NOT_FOUND" {
			return "", "", ErrIdentityUnknown
		} else if selector == "" && (result.Error.Code == "IDENTITY_REQUIRED" || result.Error.Code == "PANE_NOT_FOUND") {
			return "", "", errNoCaller
		}
	}
	return "", "", ErrIdentityUnverified
}

// EditCaller keeps the optional canonical ID separate from the display label.
// It fails only when Core could not be asked, never because no agent runs the
// command.
func EditCaller(core string, stop func() bool) (string, *string, error) {
	id, name, err := observeIdentity(core, "", stop)
	if errors.Is(err, errNoCaller) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	return id, &name, nil
}

// PublisherLabel observes the caller of a CLI edit. It is display-only,
// independent of the original creator and notification recipient.
func PublisherLabel(core string, stop func() bool) *string {
	_, name, _ := EditCaller(core, stop)
	return name
}

// ObserveCaller names the calling agent as the publisher and the owner of the
// new page. A name alone is never a routing target. A dashboard has no owner
// field: it keeps the creation recipient, whose machine comes only from
// Remote's public status.
func (c *Create) ObserveCaller(core string, door Door, stop func() bool) {
	id, name, err := observeIdentity(core, "", stop)
	if err != nil {
		return
	}
	c.Publisher = name
	if id == "" {
		return
	}
	if c.PageType != "shell" {
		c.Owner = object{"id": id, "name": name}
	} else if door.Machine != "" {
		c.Recipient = object{"agentId": id, "machineId": door.Machine}
	}
}

// Resolve only new operations after checking the durable outcome and revision.
// A retry must not depend on today's directory or change the observed label.
func (s *Server) resolveSelection(ctx context.Context, action string, body object) error {
	var key, field string
	switch action {
	case "question.agent":
		key, field = "selector", "agent"
	case "page.set":
		key, field = "owner", "owner"
	default:
		return nil
	}
	selector, ok := body[key].(string)
	if !ok {
		return nil
	}
	agent, err := LookupIdentity(s.core, selector, func() bool { return ctx.Err() != nil })
	if err != nil {
		return err
	}
	delete(body, key)
	body[field] = agent
	return nil
}

// AttributeResource takes the agent from the calling pane, never a CLI argument.
func AttributeResource(edit object, writer, core string, stop func() bool) error {
	id, name, err := observeIdentity(core, "", stop)
	if err != nil || id == "" {
		return ErrIdentityUnverified
	}
	attribute(edit, writer)
	edit["attribution"].(object)["displayAgent"] = object{"id": id, "name": name}
	return nil
}
