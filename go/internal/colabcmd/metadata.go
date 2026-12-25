package colabcmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func (c *command) structured(ctx context.Context, id, revision, kind, action string, body, receipt object) error {
	if !colabmodel.ValidGeneratedID(id) {
		return colabstore.ErrInvalid
	}
	var blocksReceipt *colabschema.BlockReceipt
	var release []string
	if kind == "blocks" && revision == "" && body["attachments"] == nil {
		done, err := serve.EditBlocks(ctx, c.root, serve.CommandEdit{Page: id, Agent: c.batchAgent(), Holder: c.caller.id, NeedsLock: c.caller.agent, Ops: body["ops"].([]any)})
		if err != nil {
			return err
		}
		if done != nil {
			return c.commandEdited(ctx, id, done, receipt)
		}
	}
	// Without a serve that takes it, the command prepares the batch itself.
	operation, out, err := republish(ctx, func(operation string) (*colabstore.Outcome, error) {
		return c.structuredOnce(ctx, id, operation, revision, kind, action, body, &blocksReceipt, &release)
	})
	if err != nil {
		return err
	}
	if len(release) > 0 {
		c.releasePatch(ctx, id, release, receipt, nil)
	}
	return c.structuredReceipt(id, operation, out, blocksReceipt, receipt)
}

// republish prepares a change again, from a fresh read and under a new
// operation ID, while the page moves between its read and its commit. That
// confirmed refusal wrote nothing. The page also moves when a serve joins its
// stored changes, which keeps the revision: so a revision fence is publish's
// own to check on each read, and it ends this with colabstore.ErrConflict.
func republish(ctx context.Context, publish func(string) (*colabstore.Outcome, error)) (string, *colabstore.Outcome, error) {
	for start := time.Now(); ; {
		id := newID()
		out, err := publish(id)
		if !errors.Is(err, serve.ErrStaleBase) || time.Since(start) > serve.WriteWait || serve.Pause(ctx) != nil {
			return id, out, err
		}
	}
}

// commandEdited reports a batch that the serve made.
func (c *command) commandEdited(ctx context.Context, id string, done *serve.CommandEdited, receipt object) error {
	if done.Released != "" {
		receipt["lockRelease"] = object{"confirmed": true, "released": done.Release, "operationId": done.Released}
	} else if len(done.Release) > 0 {
		c.releasePatch(ctx, id, done.Release, receipt, nil)
	}
	return c.structuredReceipt(id, newID(), &done.Outcome, &done.Receipt, receipt)
}

func (c *command) structuredOnce(ctx context.Context, id, operation, revision, kind, action string, body object, blocksReceipt **colabschema.BlockReceipt, release *[]string) (*colabstore.Outcome, error) {
	return serve.EditAs(ctx, c.root, c.exe, id, operation, func() string { return c.editor(kind) }, func(v *page.View) (colabdecoder.ContentEdit, error) {
		if revision != "" && v.Revision != revision {
			return colabdecoder.ContentEdit{}, colabstore.ErrConflict
		}
		if kind == "blocks" {
			*blocksReceipt = &colabschema.BlockReceipt{}
			blocks, _ := v.Content["blocks"].(object)
			if err := pageops.ResolveOps(id, blocks, body["ops"].([]any)); err != nil {
				return colabdecoder.ContentEdit{}, err
			}
			attachments, _ := body["attachments"].(object)
			var err error
			if *release, err = requireBlockLock(v, id, c.caller, body["ops"].([]any), attachments); err != nil {
				return colabdecoder.ContentEdit{}, err
			}
		}
		return colabdecoder.ContentEdit{Structured: object{"kind": kind, "action": action, "body": body}, Receipt: *blocksReceipt}, nil
	})
}

// batchAgent is editor for a batch. blockCaller asked already who an agent is.
func (c *command) batchAgent() string {
	if c.caller.agent && c.caller.id != "" && c.caller.as == "" {
		return c.caller.name
	}
	return c.editor("blocks")
}

// editor names the agent that runs a block command, for the page store. Nobody
// else asks, and looking it up takes a process.
func (c *command) editor(kind string) string {
	if since, _ := c.pageStore(); kind != "blocks" || since == 0 {
		return ""
	}
	if name := serve.PublisherLabel(c.core, c.stop.Load); name != nil {
		return *name
	}
	return ""
}

func (c *command) structuredReceipt(id, operation string, out *colabstore.Outcome, blocksReceipt *colabschema.BlockReceipt, receipt object) error {
	receipt["operationId"], receipt["pageId"], receipt["changed"] = operation, id, out.Status == "committed"
	// Releasing the caller's lock already moved the page on.
	if receipt["revision"] == nil {
		receipt["revision"] = out.Revision
	}
	publicationReceipt(receipt, out)
	if blocksReceipt != nil {
		receipt["ops"] = blocksReceipt.Ops
		if _, ok := receipt["blockIds"]; ok {
			receipt["blockIds"], receipt["droppedHunks"] = pageops.NewBlocks(*blocksReceipt), blocksReceipt.Dropped
		}
	}
	return c.print(receipt)
}

func (c *command) metadata(ctx context.Context, verb, id string, args []string) error {
	kind, action := verb, "page."+verb
	body := object{}
	revision := ""
	if i := slices.Index(args, "--expected-revision"); i >= 0 {
		if i+1 >= len(args) || args[i+1] == "" {
			return colabstore.ErrInvalid
		}
		revision = args[i+1]
		args = slices.Delete(args, i, i+2)
	}
	switch verb {
	case "title", "icon", "state":
		if len(args) != 1 {
			return colabstore.ErrInvalid
		}
		body[verb] = strings.TrimSpace(args[0])
		if verb == "title" && body[verb] == "" {
			return says(errInputInvalid, "The title was not changed: a page needs one. Give at least one character.")
		}
		if verb == "state" {
			if !colabschema.ValidMetaValue("pageState", args[0]) {
				return errInputInvalid
			}
			kind = "pagestate"
		}
		if verb == "icon" && args[0] == "--clear" {
			body["icon"] = nil
		}
	case "creator":
		// The creator new question drafts name; attributed to this editor.
		if len(args) != 1 {
			return colabstore.ErrInvalid
		}
		identity, err := c.identity(strings.TrimSpace(args[0]))
		if err != nil {
			return err
		}
		kind, action, body["agent"] = "creator", "creator.set", identity
	case "convert":
		kind = "conversion"
		if slices.Equal(args, []string{"--yes"}) {
			body["convertedAt"] = json.Number(strconv.FormatInt(time.Now().UnixMilli(), 10))
		} else if len(args) == 2 && slices.Contains(args, "--revert") && slices.Contains(args, "--yes") {
			action = "page.revert"
		} else {
			return colabstore.ErrInvalid
		}
	case "set":
		kind = "workfields"
		for len(args) > 0 {
			flag, ok := strings.CutPrefix(args[0], "--")
			key, clear := strings.CutPrefix(flag, "clear-")
			args = args[1:]
			if _, dup := body[key]; !ok || dup || !slices.Contains([]string{"priority", "next", "blocked", "team", "owner", "agent"}, key) {
				return colabstore.ErrInvalid
			}
			if clear {
				if key == "priority" {
					return colabstore.ErrInvalid
				}
				body[key] = nil
			} else {
				if len(args) == 0 {
					return colabstore.ErrInvalid
				}
				if key == "priority" && !colabschema.ValidMetaValue(key, args[0]) {
					return errInputInvalid
				}
				value := strings.TrimSpace(args[0])
				if key == "owner" || key == "agent" {
					identity, err := c.identity(value)
					if err != nil {
						return err
					}
					body[key] = identity
				} else {
					body[key] = value
				}
				args = args[1:]
			}
		}
	default:
		return colabstore.ErrInvalid
	}
	id, err := c.expandPageID(ctx, id)
	if err != nil {
		return err
	}
	return c.structured(ctx, id, revision, kind, action, body, object{})
}

func (c *command) identity(selector string) (object, error) {
	agent, _, err := c.selectAgent(selector)
	return agent, err
}

func (c *command) selectAgent(selector string) (object, bool, error) {
	if selector == "" {
		return nil, false, colabstore.ErrInvalid
	}
	agent, err := serve.LookupIdentity(c.core, selector, c.stop.Load)
	if err == nil {
		return agent, true, nil
	}
	if errors.Is(err, serve.ErrIdentityUnknown) {
		return nil, false, errors.New("COLAB_QUESTION_AGENT_UNKNOWN")
	}
	if colabmodel.ValidCoreID(selector) {
		return object{"id": selector, "name": selector}, false, nil
	}
	return nil, false, err
}

func (c *command) question(ctx context.Context, verb, selector string, args []string) error {
	if verb == "reask" {
		return c.reask(ctx, selector, args)
	}
	if (verb == "ls" || verb == "list") && len(args) == 0 {
		return serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
			id, err := resolvePage(ctx, o, selector)
			if err != nil {
				return err
			}
			v, err := o.Read(ctx, id)
			if err != nil {
				return err
			}
			rows, err := o.QuestionStates(ctx, v, false)
			if err != nil {
				return err
			}
			if c.json {
				return c.print(object{"pageId": id, "revision": v.Revision, "questions": rows})
			}
			for _, row := range rows {
				q := row.(object)
				agent, _ := q["agent"].(object)
				name, _ := agent["name"].(string)
				if name == "" {
					name = "On this page"
				}
				if _, err := fmt.Fprintf(c.out, "%s  %s · %s · %s\n", q["id"], q["state"], name, q["title"]); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if !slices.Contains([]string{"add", "handle", "reopen"}, verb) {
		return colabstore.ErrInvalid
	}
	body, receipt := object{}, object{}
	var revision, agent string
	if verb != "add" {
		if len(args) == 0 {
			return colabstore.ErrInvalid
		}
		body["id"] = args[0]
		args = args[1:]
	}
	for len(args) > 0 {
		if len(args) < 2 || args[1] == "" || !strings.HasPrefix(args[0], "--") {
			return colabstore.ErrInvalid
		}
		key, value := strings.TrimPrefix(args[0], "--"), args[1]
		args = args[2:]
		switch {
		case key == "expected-revision" && revision == "":
			revision = value
		case verb == "add" && key == "agent" && agent == "":
			agent = value
		case verb == "add" && slices.Contains([]string{"id", "group", "title"}, key) && body[key] == nil:
			body[key] = value
		default:
			return fmt.Errorf("%w: question %s does not take --%s (or repeats it). question add takes --id, --agent, --title, --group and --expected-revision; a question's text and choices are its question block's props.", errInputInvalid, verb, key)
		}
	}
	if key, _ := body["id"].(string); !colabmodel.ValidGeneratedID(key) {
		if verb == "add" {
			return says(errInputInvalid, "The question was not added: --id takes a new UUID. uuidgen | tr A-Z a-z makes one.")
		}
		return says(errInputInvalid, "The question was not changed: %q is not a question ID. tmt colab question ls PAGE lists them.", key)
	}
	var id string
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		var err error
		id, err = resolvePage(ctx, o, selector)
		return err
	})
	if err != nil {
		return err
	}
	if agent != "" {
		identity, verified, err := c.selectAgent(agent)
		if err != nil {
			return err
		}
		body["agent"] = identity
		receipt["identityVerified"] = verified
	}
	return c.structured(ctx, id, revision, "questions", "question."+verb, body, receipt)
}

// publicationReceipt adds what a committed write published, as the native
// receipt does, and when the page's history was reclaimed to admit it.
func publicationReceipt(receipt object, out *colabstore.Outcome) {
	if out.Reclaimed > 0 {
		receipt["historyReclaimedAtMs"] = out.Reclaimed
	}
	if out.Status == "committed" && out.Position != nil {
		receipt["streamId"], receipt["count"] = out.Key.StreamID, out.Count
		receipt["seq"], receipt["envelopeHash"] = out.Position.Seq, out.Position.Hash
	}
}

// Reasking edits a structured question in place. The block owner records
// the previous round and validates the merged props before publication.
func (c *command) reask(ctx context.Context, id string, args []string) error {
	var err error
	if c.caller, args, err = c.blockCaller(args); err != nil {
		return err
	}
	if len(args) == 2 && strings.HasPrefix(args[1], "--file=") {
		args = []string{args[0], "--file", strings.TrimPrefix(args[1], "--file=")}
	}
	if len(args) != 3 || args[1] != "--file" || args[2] == "-" {
		return errInputInvalid
	}
	raw, err := readSource(c.stdin, args[2])
	if err != nil {
		return err
	}
	value, err := decodeInput(raw)
	fields, ok := value.(object)
	if err != nil || !ok {
		return colabstore.ErrInvalid
	}
	invalid := fmt.Errorf("%w: A round file is JSON with any of title, description, kind, choices and other. Nothing was written.", errInputInvalid)
	if len(fields) == 0 {
		return invalid
	}
	op := object{"op": "reask", "id": args[0]}
	for key, value := range fields {
		switch key {
		case "title":
			op["text"] = value
			delete(fields, key)
		case "kind", "description", "choices", "other":
		default:
			return invalid
		}
	}
	if len(fields) > 0 {
		op["props"] = fields
	}
	return c.structured(ctx, id, "", "blocks", "block.batch", object{"ops": []any{op}}, object{})
}
