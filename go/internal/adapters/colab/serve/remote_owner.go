package serve

import (
	"net/http"
	"strings"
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
	return method == http.MethodGet && (details || strings.HasPrefix(name, "/api/pages/after/"))
}

func remoteOwnerFrame(f frame) bool {
	switch f.Type {
	case "hello", "subscribe", "ack", "awareness", "object", "chunk", "append", "save", "savestatus",
		"blocks", "page-join", "page-change", "page-earlier":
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

// pageMember is a network principal that needs a role on each page.
func (p *peer) pageMember() bool { return p.device.MemberID != "" && !p.device.RemoteOwner() }
