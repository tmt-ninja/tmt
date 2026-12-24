package page

import (
	"bytes"
	"cmp"
	"context"
	wire "encoding/binary"
	"encoding/json"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"maps"
	"slices"
	"strings"
)

type Quote struct {
	Exact  string `json:"exact"`
	Prefix string `json:"prefix"`
	Suffix string `json:"suffix"`
}
type BlockAnchor struct {
	Block string `json:"block"`
	Quote *Quote `json:"quote,omitempty"`
}
type Reference struct {
	Writer string `json:"writer"`
	Id     string `json:"id"`
}
type Comment struct {
	QuestionID  string              `json:"questionId,omitempty"`
	Writer      string              `json:"writer"`
	Id          string              `json:"id"`
	Revision    string              `json:"revision"`
	Sequence    string              `json:"sequence"`
	Deleted     bool                `json:"deleted"`
	Body        string              `json:"body"`
	DeviceName  string              `json:"deviceName"`
	Guest       bool                `json:"guest,omitzero"` // not the owner's words
	Own         bool                `json:"own,omitzero"`   // for whoever asks through an address: theirs
	At          string              `json:"at"`
	Attachments []CommentAttachment `json:"attachments,omitempty"`
}
type CommentAttachment struct {
	Id        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	SizeBytes uint64 `json:"sizeBytes"`
}
type Thread struct {
	Writer        string    `json:"writer"`
	Id            string    `json:"id"`
	Revision      string    `json:"revision"`
	Anchor        any       `json:"anchor"`
	Resolved      bool      `json:"resolved"`
	Deleted       bool      `json:"deleted"`
	DeviceName    string    `json:"deviceName"`
	Guest         bool      `json:"guest,omitzero"`
	Own           bool      `json:"own,omitzero"`
	At            string    `json:"at"`
	Comments      []Comment `json:"comments"`
	Status        Object    `json:"status,omitempty"`
	Notifications []Object  `json:"notifications,omitempty"`
}
type Reply struct {
	RequestID string `json:"requestId"`
	AgentID   string `json:"agentId"`
	Body      string `json:"body"`
}
type Ask struct {
	intentOnly  bool
	Writer      string   `json:"writer"`
	OperationID string   `json:"operationId"`
	DeviceName  string   `json:"deviceName"`
	AgentName   string   `json:"agentName"`
	Agent       string   `json:"agent"`
	Machine     string   `json:"machine"`
	Thread      string   `json:"thread"`
	MessageIDs  []string `json:"messageIds"`
	IssuedAt    uint64   `json:"issuedAt"`
	ExpiresAt   uint64   `json:"expiresAt"`
	Message     string   `json:"message"`
	State       string   `json:"state"`
	Reason      any      `json:"reason"`
	RequestID   any      `json:"requestId"`
	Reply       *Reply   `json:"reply"`
}
type Conversations struct {
	Format         string                     `json:"format"`
	Version        int                        `json:"version"`
	SpaceID        string                     `json:"spaceId"`
	PageID         string                     `json:"pageId"`
	Title          string                     `json:"title"`
	Epoch          string                     `json:"epoch"`
	MembershipHead colabmodel.PublicationHead `json:"membershipHead"`
	Threads        []Thread                   `json:"threads"`
	Asks           []Ask                      `json:"asks"`
}

func str(v any) string     { s, _ := v.(string); return s }
func integer(v any) uint64 { n, _ := colabmodel.Decimal(str(v), true); return n }
func ref(v any) Reference  { m := object(v); return Reference{str(m["writer"]), str(m["id"])} }
func quote(m Object) *Quote {
	if m == nil {
		return nil
	}
	return &Quote{str(m["exact"]), str(m["prefix"]), str(m["suffix"])}
}
func anchor(v any) any {
	m := object(v)
	if m == nil {
		return nil
	}
	if block := str(m["block"]); block != "" {
		return BlockAnchor{block, quote(object(m["quote"]))}
	}
	return quote(m)
}
func latest(records []Object) Object {
	slices.SortFunc(records, func(a, b Object) int { return cmp.Compare(integer(a["revision"]), integer(b["revision"])) })
	var last Object
	for i, r := range records {
		if integer(r["revision"]) != uint64(i+1) || i == 0 && r["deleted"] == true || last["deleted"] == true {
			return nil
		}
		if i > 0 && r["kind"] == "comment" && (ref(r["thread"]) != ref(last["thread"]) || integer(r["sequence"]) != integer(last["sequence"]) || r["questionId"] != last["questionId"]) {
			return nil
		}
		last = r
	}
	return last
}
func compareComment(a, b Comment) int {
	return cmp.Or(cmp.Compare(integer(a.Sequence), integer(b.Sequence)), cmp.Compare(a.Writer, b.Writer), cmp.Compare(a.Id, b.Id))
}

// Only root-reachable causal chains count. A disconnected cycle cannot win.
func (t *Thread) resolve(actions, notifications []Object) {
	if t.Deleted || t.Id == t.Writer && t.Anchor == nil {
		return
	}
	type item struct {
		action Object
		depth  int
	}
	var queue []item
	children := map[Reference][]Object{}
	for _, a := range actions {
		if ref(a["thread"]) != (Reference{t.Writer, t.Id}) {
			continue
		}
		if a["previous"] == nil {
			queue = append(queue, item{a, 1})
		} else {
			r := ref(a["previous"])
			children[r] = append(children[r], a)
		}
	}
	var best Reference
	depth := 0
	for len(queue) > 0 {
		step := queue[0]
		queue = queue[1:]
		a := step.action
		r := Reference{str(a["senderDevice"]), str(a["actionId"])}
		if step.depth > depth || step.depth == depth && (r.Writer > best.Writer || r.Writer == best.Writer && r.Id > best.Id) {
			best = r
			depth = step.depth
			t.Status = maps.Clone(a)
			t.Status["ref"] = r
			t.Status["depth"] = depth
			t.Resolved = a["resolved"] == true
		}
		for _, child := range children[r] {
			queue = append(queue, item{child, step.depth + 1})
		}
		delete(children, r)
	}
	recipients, _ := t.Status["recipients"].([]any)
	for _, n := range notifications {
		if ref(n["status"]) != best {
			continue
		}
		for _, recipient := range recipients {
			if object(recipient)["operationId"] == n["operationId"] {
				t.Notifications = append(t.Notifications, n)
				break
			}
		}
	}
	slices.SortFunc(t.Notifications, func(a, b Object) int { return cmp.Compare(str(a["operationId"]), str(b["operationId"])) })
}

func (c *Conversations) project(own map[string]Object, keys map[string][32]byte, owners map[string]bool) {
	var actions, notifications []Object
	comments := map[Reference][]Comment{}
	for _, writer := range slices.Sorted(maps.Keys(own)) {
		key, ok := keys[writer]
		if !ok {
			continue
		}
		roots := own[writer]
		groups := map[string][]Object{}
		for _, root := range []string{"threads", "messages"} {
			for cell, value := range object(roots[root]) {
				r := object(value)
				if r["senderDevice"] != writer || r["spaceId"] != c.SpaceID || r["pageId"] != c.PageID || r["epoch"] != c.Epoch || colabschema.ValidateOwnRecord(root, cell, r) != nil {
					continue
				}
				switch r["kind"] {
				case "thread-status":
					if owners[writer] {
						actions = append(actions, r)
					}
				case "thread-notification":
					notifications = append(notifications, r)
				case "thread", "comment":
					id := str(r["kind"]) + ":" + str(r["threadId"]) + str(r["messageId"])
					groups[id] = append(groups[id], r)
				}
			}
		}
		for _, k := range slices.Sorted(maps.Keys(groups)) {
			r := latest(groups[k])
			if r == nil {
				continue
			}
			if r["kind"] == "thread" {
				c.Threads = append(c.Threads, Thread{Writer: writer, Id: str(r["threadId"]), Revision: str(r["revision"]), Anchor: anchor(r["anchor"]), Resolved: r["resolved"] == true, Deleted: r["deleted"] == true, DeviceName: str(r["deviceName"]), At: str(r["at"])})
			} else {
				target := ref(r["thread"])
				comment := Comment{QuestionID: str(r["questionId"]), Writer: writer, Id: str(r["messageId"]), Revision: str(r["revision"]), Sequence: number(integer(r["sequence"])), Deleted: r["deleted"] == true, Body: str(r["body"]), DeviceName: str(r["deviceName"]), At: str(r["at"])}
				if !comment.Deleted {
					files, _ := r["attachments"].([]any)
					for _, file := range files {
						d := object(file)
						comment.Attachments = append(comment.Attachments, CommentAttachment{str(d["attachmentId"]), str(d["filename"]), str(d["mediaType"]), integer(d["plaintextBytes"])})
					}
				}
				comments[target] = append(comments[target], comment)
			}
		}
		for _, op := range slices.Sorted(maps.Keys(object(roots["intents"]))) {
			if ask := c.ask(writer, op, key, roots); ask != nil {
				c.Asks = append(c.Asks, *ask)
			}
		}
	}
	for i := range c.Threads {
		t := &c.Threads[i]
		t.Comments = comments[Reference{t.Writer, t.Id}]
		slices.SortFunc(t.Comments, compareComment)
		t.resolve(actions, notifications)
	}
}

// markGuests marks what a known writer signed who is not the owner.
func (c *Conversations) markGuests(owners map[string]bool) {
	guests := map[string]bool{}
	for id, owner := range owners {
		guests[id] = !owner
	}
	for i := range c.Threads {
		t := &c.Threads[i]
		t.Guest = guests[t.Writer]
		for j := range t.Comments {
			t.Comments[j].Guest = guests[t.Comments[j].Writer]
		}
	}
}

func (c *Conversations) ask(writer, op string, key [32]byte, roots Object) *Ask {
	value := object(object(roots["intents"])[op])
	if value["kind"] != "ask" || colabschema.ValidateOwnRecord("intents", op, value) != nil {
		return nil
	}
	signed := object(value["signed"])
	input, _ := colabmodel.Binary(str(signed["input"]), 16<<10)
	signature, _ := colabmodel.Binary(str(signed["signature"]), 64)
	f, ok := colabmodel.Fields(input, 15, 16<<10)
	if !ok || !colabmodel.VerifySignature(key[:], input, signature) || string(f[2]) != c.SpaceID || string(f[3]) != c.PageID || string(f[8]) != op || string(f[10]) != writer || len(f[5]) < 4 {
		return nil
	}
	ids, ok := colabmodel.Fields(f[5][4:], int(wire.BigEndian.Uint32(f[5])), 10240)
	if !ok {
		return nil
	}
	message, _ := colabmodel.Binary(str(signed["finalBytes"]), 64<<10)
	a := &Ask{Writer: writer, OperationID: op, DeviceName: str(value["deviceName"]), AgentName: str(value["agentName"]), Machine: string(f[6]), Agent: string(f[7]), Thread: string(f[4]), IssuedAt: integer(string(f[13])), ExpiresAt: integer(string(f[14])), Message: string(message), State: "uncertain"}
	for _, id := range ids {
		a.MessageIDs = append(a.MessageIDs, string(id))
	}
	var states []Object
	for _, raw := range object(roots["messages"]) {
		r := object(raw)
		if r["operationId"] == op && r["kind"] == "ask-state" {
			states = append(states, r)
		}
	}
	a.intentOnly = len(states) == 0
	slices.SortFunc(states, func(a, b Object) int { return cmp.Compare(integer(a["revision"]), integer(b["revision"])) })
	transitions := map[string]string{"dispatching": "held accepted uncertain failed refused cancelled expired", "held": "accepted uncertain refused cancelled", "uncertain": "held accepted refused cancelled abandoned"}
	for i, r := range states {
		state := str(r["state"])
		if i > 0 && a.State != state && !slices.Contains(strings.Fields(transitions[a.State]), state) || a.RequestID != nil && a.RequestID != r["requestId"] {
			return nil
		}
		a.State = state
		a.RequestID = r["requestId"]
		a.Reason = r["reason"]
	}
	if reply := object(object(roots["replies"])[op]); reply != nil {
		if a.State != "accepted" || reply["operationId"] != op || reply["agentId"] != a.Agent || reply["requestId"] != a.RequestID {
			return nil
		}
		a.Reply = &Reply{str(a.RequestID), a.Agent, str(reply["body"])}
	}
	return a
}

func (c Conversations) eachAnswer(devices map[string]bool, visit func(Comment)) {
	for _, thread := range c.Threads {
		if thread.Deleted {
			continue
		}
		for _, comment := range thread.Comments {
			if comment.Deleted || !devices[comment.Writer] || comment.QuestionID == "" {
				continue
			}
			visit(comment)
		}
	}
}

func (c Conversations) Questions(registry []any, devices map[string]bool) ([]any, []string) {
	rows, pending, _ := c.questionRows(registry, devices, nil, nil)
	return rows, pending
}

func (c Conversations) questionRows(registry []any, devices map[string]bool, current map[string]*string, recorded map[colabstore.AnswerKey]*string) ([]any, []string, error) {
	latest, earlier := map[string]Comment{}, map[string]Comment{}
	c.eachAnswer(devices, func(comment Comment) {
		slot := latest
		form, bound := recorded[colabstore.AnswerKey{Writer: comment.Writer, Message: comment.Id}]
		if bound && !FormApplies(form, current[comment.QuestionID]) {
			slot = earlier
		}
		if prev, ok := slot[comment.QuestionID]; !ok || compareComment(prev, comment) < 0 {
			slot[comment.QuestionID] = comment
		}
	})
	out := []any{}
	pending := []string{}
	for _, entry := range registry {
		q := maps.Clone(object(entry))
		id := str(q["id"])
		for i, slot := range []map[string]Comment{earlier, latest} {
			answer, ok := slot[id]
			if !ok {
				continue
			}
			body := answer.Body
			var prompt any
			if raw := recorded[colabstore.AnswerKey{Writer: answer.Writer, Message: answer.Id}]; raw != nil {
				form, err := ParseForm([]byte(*raw))
				if err != nil {
					return nil, nil, err
				}
				body, prompt = form.selection(body), form.Prompt
			}
			text := []rune(strings.Join(strings.Fields(body), " "))
			excerpt := string(text[:min(len(text), 200)])
			ref := Object{"writer": answer.Writer, "id": answer.Id, "revision": answer.Revision}
			if i == 0 {
				q["earlierAnswer"] = Object{"answer": excerpt, "prompt": prompt, "answerRef": ref}
				continue
			}
			if q["state"] == "open" {
				q["state"] = "answered"
			}
			q["answer"], q["answeredAt"], q["answerRef"] = excerpt, answer.At, ref
		}
		if q["state"] == "open" {
			pending = append(pending, id)
		}
		out = append(out, q)
	}
	return out, pending, nil
}

// ErrThreadNotFound reports a status change naming no live thread on the page.
var (
	ErrThreadNotFound = errors.New("COLAB_THREAD_NOT_FOUND")
	ErrThreadInactive = errors.New("COLAB_THREAD_INACTIVE")
)

// StatusEdit is one local-device Resolve or Reopen of an annotation thread.
type StatusEdit struct {
	Thread, ActionID, At string
	Resolved             bool
	AgentName            *string
}

// PrepareStatus freezes one immutable thread-status action from the local
// writer. An unchanged status returns no publication. Labels grant no authority.
func (o *Owner) PrepareStatus(ctx context.Context, v *View, w Writer, op string, e StatusEdit) (*Publication, Object, error) {
	if !colabmodel.ValidGeneratedID(e.Thread) || !colabmodel.ValidGeneratedID(e.ActionID) {
		return nil, nil, ErrInvalid
	}
	c := v.Conversations()
	var target *Thread
	for i := range c.Threads {
		if c.Threads[i].Id != e.Thread {
			continue
		}
		if target != nil {
			return nil, nil, ErrInvalid
		}
		target = &c.Threads[i]
	}
	if target == nil {
		return nil, nil, ErrThreadNotFound
	}
	if target.Deleted || target.Id == target.Writer && target.Anchor == nil {
		return nil, nil, ErrThreadInactive
	}
	if target.Resolved == e.Resolved {
		return nil, nil, nil
	}
	var previous any
	if r, ok := target.Status["ref"].(Reference); ok {
		previous = r
	}
	var agent any
	if e.AgentName != nil {
		agent = *e.AgentName
	}
	action := Object{"version": 1, "kind": "thread-status", "spaceId": c.SpaceID, "pageId": c.PageID, "epoch": c.Epoch,
		"senderDevice": w.ID, "revision": "1", "deleted": false, "deviceName": "Local CLI", "at": e.At, "actionId": e.ActionID,
		"thread": Reference{target.Writer, target.Id}, "previous": previous, "resolved": e.Resolved, "actor": "agent",
		"agentName": agent, "recipients": []any{}}
	// Validate the stored JSON shape, as the projection reads it.
	raw, err := json.Marshal(action)
	if err != nil {
		return nil, nil, err
	}
	var stored Object
	key := e.ActionID + ":thread-status"
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err = d.Decode(&stored); err != nil || colabschema.ValidateOwnRecord("messages", key, stored) != nil {
		return nil, nil, ErrInvalid
	}
	p, err := o.PrepareOwn(ctx, v, w, op, []Record{{Root: "messages", Key: key, Value: stored}})
	if err != nil || p == nil {
		return nil, nil, cmp.Or(err, ErrInvalid)
	}
	return p, stored, nil
}
