package ops

import (
	"strconv"
	"strings"
)

// Requests overlay (requests.rs): open row annotations the user sent and
// requests waiting on the user, from bounded request windows.

const (
	requestPage  = 50
	requestPages = 4
)

// Window is a bounded list of request items.
type Window struct {
	Items    []any
	Complete bool
}

func requestWindow(fetch func(*Object) (any, *SquadError), filter *Object) (*Window, *SquadError) {
	window := &Window{}
	var before any
	for range requestPages {
		input := filter.Clone()
		input.Set("limit", Num(requestPage))
		if before != nil {
			input.Set("before", before)
		}
		page, err := fetch(input)
		if err != nil {
			return nil, err
		}
		items, _ := Arr(Path(page, "items"))
		window.Items = append(window.Items, items...)
		if before = Path(page, "nextBefore"); before == nil {
			window.Complete = true
			return window, nil
		}
	}
	return window, nil
}

func annotationTag(squad, row string) string { return "[" + squad + " · " + row + "] " }

func openRequest(item any) bool {
	kind, _ := Str(Path(item, "kind"))
	status, _ := Str(Path(item, "final", "status"))
	return kind == "request" && status == "not_submitted"
}

func requestSender(item any) (string, bool) { return Str(Path(item, "sender", "identityId")) }

// leadingJSONString is serde_json's stream read of one string value: its
// text and the bytes it took, leading whitespace included.
func leadingJSONString(text string) (string, int, bool) {
	start := len(text) - len(strings.TrimLeft(text, " \t\n\r"))
	if start >= len(text) || text[start] != '"' {
		return "", 0, false
	}
	for i := start + 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '"':
			value, err := Decode([]byte(text[start : i+1]))
			s, ok := value.(string)
			return s, i + 1, err == nil && ok
		}
	}
	return "", 0, false
}

func noteAnnotations(room *Window, me, squad, lead string) []any {
	prefix := "[" + squad + " · notes L"
	var found []any
	for _, item := range room.Items {
		sender, _ := requestSender(item)
		recipient, _ := Str(Path(item, "recipientId"))
		if !openRequest(item) || sender != me || recipient != lead {
			continue
		}
		preview, _ := Str(Path(item, "preview"))
		rest, ok := strings.CutPrefix(preview, prefix)
		if !ok {
			continue
		}
		lineText, rest, ok := strings.Cut(rest, " ")
		if !ok {
			continue
		}
		line, err := strconv.ParseUint(lineText, 10, 64)
		if err != nil || line == 0 || strings.HasPrefix(lineText, "+") {
			continue
		}
		quote, used, ok := leadingJSONString(rest)
		if !ok || !strings.HasPrefix(rest[used:], "] ") {
			continue
		}
		found = append(found, Obj("requestId", Path(item, "requestId"), "line", Num(int64(line-1)), "quote", quote))
	}
	return found
}

func rowAnnotations(room *Window, me, squad string, rows []string, names map[string]string) map[string]*Object {
	found := map[string]*Object{}
	for _, item := range room.Items {
		if sender, _ := requestSender(item); !openRequest(item) || sender != me {
			continue
		}
		preview, _ := Str(Path(item, "preview"))
		for _, row := range rows {
			rest, ok := strings.CutPrefix(preview, strings.TrimRight(annotationTag(squad, row), " "))
			if !ok {
				continue
			}
			text, ok := strings.CutPrefix(rest, " ")
			if !ok {
				if text, ok = strings.CutPrefix(rest, "\n"); !ok {
					continue
				}
			}
			if _, seen := found[row]; seen {
				continue
			}
			to, _ := Str(Path(item, "recipientId"))
			if name, ok := names[to]; ok {
				to = name
			}
			found[row] = Obj("requestId", Path(item, "requestId"), "to", to, "text", text)
		}
	}
	return found
}

func waitingOnYou(inbox *Window) map[string][]any {
	found := map[string][]any{}
	for _, item := range inbox.Items {
		if sender, ok := Str(Path(item, "from", "identityId")); ok {
			found[sender] = append(found[sender], Obj("requestId", Path(item, "requestId"), "preview", Path(item, "preview"), "preparedAtMs", Path(item, "preparedAtMs")))
		}
	}
	return found
}

// eachRow visits the lead row and every section row.
func eachRow(document *Object, visit func(*Object)) {
	if lead, ok := Path(document, "squad", "lead").(*Object); ok {
		visit(lead)
	}
	sections, _ := Arr(document.Get("sections"))
	for _, section := range sections {
		rows, _ := Arr(Path(section, "rows"))
		for _, row := range rows {
			if row, ok := row.(*Object); ok {
				visit(row)
			}
		}
	}
}

func applyRequests(document *Object, squad, me string, room, inbox *Window) {
	names := map[string]string{}
	eachRow(document, func(row *Object) {
		id, idOK := Str(row.Get("id"))
		name, nameOK := Str(row.Get("name"))
		if idOK && nameOK {
			names[id] = name
		}
	})
	var rows []string
	for _, id := range sortedKeys(names) {
		rows = append(rows, names[id])
	}
	annotations := rowAnnotations(room, me, squad, rows, names)
	lead, _ := Str(Path(document, "squad", "lead", "id"))
	notes := noteAnnotations(room, me, squad, lead)
	if squadObject, ok := document.Get("squad").(*Object); ok {
		if len(notes) == 0 {
			squadObject.Remove("noteAnnotations")
		} else {
			squadObject.Set("noteAnnotations", notes)
		}
	}
	waiting := waitingOnYou(inbox)
	eachRow(document, func(row *Object) {
		name, _ := Str(row.Get("name"))
		id, _ := Str(row.Get("id"))
		var annotation any
		if found, ok := annotations[name]; ok {
			annotation = found
		}
		row.Set("annotation", annotation)
		items := waiting[id]
		if items == nil {
			items = []any{}
		}
		row.Set("waitingOnYou", items)
	})
	document.Set("olderRequestsNotShown", !(room.Complete && inbox.Complete))
}

// SentRequests are the user's requests in the squad room.
type SentRequests struct {
	Me   string
	Room *Window
}

// RoomWindow pages requests.list for the squad's room.
func RoomWindow(core *Core, squad *Squad) (*Window, *SquadError) {
	return requestWindow(func(input *Object) (any, *SquadError) { return core.API("requests.list", input) }, Obj("roomId", squad.RoomID))
}

// Inbox reads the user's inbox, up to the window's size (board.inbox: the
// `inbox` page, read on the API session without acknowledging anything).
func Inbox(core *Core, me string) (*Window, *SquadError) { return inboxOf(core, me, nil) }

// inboxOf is the inbox, or only what one sender has in it.
func inboxOf(core *Core, me string, sender *string) (*Window, *SquadError) {
	input := Obj("identityId", me, "limit", Num(requestPage*requestPages))
	if sender != nil {
		input.Set("originatorId", *sender)
	}
	inbox, err := core.API("board.inbox", input)
	if err != nil {
		return nil, err
	}
	items, ok := Arr(Path(inbox, "items"))
	if !ok {
		return nil, unavailable("Core returned no inbox items.")
	}
	more, _ := Path(inbox, "more").(bool)
	return &Window{Items: items, Complete: !more}, nil
}

// OverlayRequests applies annotations and waiting requests to a squad document.
func OverlayRequests(core *Core, squad *Squad, me *Me, document *Object, room *Window) (*SentRequests, *Window, *SquadError) {
	if me == nil {
		empty := &Window{Complete: true}
		applyRequests(document, squad.Name, "", empty, empty)
		return nil, nil, nil
	}
	if room == nil {
		var err *SquadError
		if room, err = RoomWindow(core, squad); err != nil {
			return nil, nil, err
		}
	}
	inbox, err := Inbox(core, me.ID)
	if err != nil {
		return nil, nil, err
	}
	applyRequests(document, squad.Name, me.ID, room, inbox)
	return &SentRequests{Me: me.ID, Room: room}, inbox, nil
}
