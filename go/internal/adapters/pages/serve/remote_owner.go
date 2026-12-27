package serve

import (
	"net/http"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// The owner's browser on another machine works on pages: it reads, edits and
// comments. Both lists are closed. Sharing, deleting, creating, settings,
// storage, templates and everything about agents stay on this machine.

func remoteOwnerRoute(method, name string) bool {
	switch method + " " + name {
	case "GET /sync", "GET /api/session", "GET /api/pages", "GET /api/serve-release",
		"POST /api/devices/register", "POST /api/work-numbers":
		return true
	}
	_, _, details := summaryDetailsPage(name)
	return method == http.MethodGet && (details || strings.HasPrefix(name, "/api/pages/after/") || strings.HasPrefix(name, namedPagesPath) || strings.HasPrefix(name, listWithPath) || strings.HasPrefix(name, namedTopicsPath))
}

func remoteOwnerFrame(f frame) bool {
	switch f.Type {
	case "hello", "subscribe", "ack", "awareness", "object", "chunk", "append", "save", "savestatus",
		"blocks", "page-join", "page-change", "page-earlier",
		"board-join", "board-change", "board-live", "board-leave", "board-file-read", "board-file-add":
		return true
	case "metadata":
		switch f.Action {
		case "page.title", "page.icon", "page.state", "page.resource", "html.checkbox", "question.handle", "question.reopen":
			return true
		}
	case "work":
		return f.Action == "summary.set" || f.Action == "summary.clear"
	}
	return false
}

// remoteOwnerChange closes the page store's way to an edit: a change may type,
// format and edit blocks. Any other edit goes through the actions above.
func remoteOwnerChange(c colabschema.PageChange) error {
	for i, op := range c.Ops {
		if op.Edit == nil {
			continue
		}
		body, _ := op.Edit["body"].(object)
		if op.Edit["kind"] != "blocks" || op.Edit["action"] != "block.batch" {
			return colabstore.ErrDenied
		}
		if setsQuestionAgent(body) {
			return &colabschema.BlockRefused{Operation: i + 1, Op: "question", Code: "COLAB_INPUT_INVALID",
				Reason: "only a browser on the machine that runs TMT can choose which agent a question asks"}
		}
	}
	return nil
}

// setsQuestionAgent reports a batch that names or clears the agent of a
// question block. No other block has that property.
func setsQuestionAgent(batch object) bool {
	ops, _ := batch["ops"].([]any)
	return slices.ContainsFunc(ops, func(v any) bool {
		op, _ := v.(object)
		for _, key := range []string{"props", "set"} {
			props, _ := op[key].(object)
			if _, named := props["agent"]; named {
				return true
			}
		}
		unset, _ := op["unset"].([]any)
		return slices.Contains(unset, any("agent"))
	})
}

// pageMember is a network principal that needs a role on each page.
func (p *peer) pageMember() bool { return p.device.MemberID != "" && !p.device.RemoteOwner() }
