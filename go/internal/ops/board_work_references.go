package ops

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// One page owner-list read for Talk references and Agents ticket chips
// (board/work_references.rs).

const (
	workWithin       = 3 * time.Second
	workMaxPages     = 1000
	workMaxTodos     = 64
	workRefreshEvery = 60 * time.Second
)

type workStatus int

const (
	workBlocked workStatus = iota
	workStalled
	workNeedsYou
	workWorking
	workWaitingCI
	workWaitingRelease
	workDiscussing
	workUnchecked
	workUnknown
	workDone
)

func decodeWorkStatus(value any) (workStatus, bool) {
	if value == nil {
		return workUnchecked, true
	}
	text, _ := value.(string)
	status, ok := map[string]workStatus{"blocked": workBlocked, "possibly-stalled": workStalled, "needs-you": workNeedsYou,
		"working": workWorking, "waiting-ci": workWaitingCI, "waiting-release": workWaitingRelease, "discussing": workDiscussing,
		"unchecked": workUnchecked, "unknown": workUnknown, "done": workDone}[text]
	return status, ok
}

func (s workStatus) rank() int {
	switch s {
	case workBlocked, workStalled, workNeedsYou, workWorking:
		return int(s)
	case workWaitingCI, workWaitingRelease:
		return 4
	}
	return 5
}

func (s workStatus) mark() string {
	switch s {
	case workBlocked:
		return "✕"
	case workStalled:
		return "◷"
	case workNeedsYou:
		return "◆"
	case workWorking:
		return "●"
	case workWaitingCI, workWaitingRelease:
		return "○"
	case workDiscussing:
		return "◇"
	case workDone:
		return "✓"
	}
	return "·"
}

// workReference is one page, section or to-do a message can name.
type workReference struct {
	todo          bool
	number, title string
	status        workStatus
	page, block   string
}

// workReferences maps a work number or colab:// anchor to its reference;
// nil marks an ambiguous key.
type workReferences map[string]*workReference

func (r workReferences) add(number, title string, status workStatus, page, block string) {
	prefix, serial, ok := strings.Cut(number, "-")
	if !ok || len(prefix) < 1 || len(prefix) > 6 || strings.IndexFunc(prefix, func(c rune) bool { return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') }) >= 0 ||
		serial == "" || strings.IndexFunc(serial, func(c rune) bool { return c < '0' || c > '9' }) >= 0 {
		return
	}
	if value, err := strconv.ParseUint(serial, 10, 64); err != nil || value == 0 {
		return
	}
	r.insert(strings.ToUpper(number), title, status, page, block, block != "")
}

func (r workReferences) addAnchor(title string, status workStatus, page, block string, todo bool) {
	id := "colab://page/" + page
	if block != "" {
		id = "colab://block/" + page + "/" + block
	}
	r.insert(id, title, status, page, block, todo)
}

func (r workReferences) insert(id, title string, status workStatus, page, block string, todo bool) {
	if _, seen := r[id]; seen {
		r[id] = nil
		return
	}
	r[id] = &workReference{todo: todo, number: id, title: title, status: status, page: page, block: block}
}

func (r workReferences) get(number string) *workReference {
	if strings.HasPrefix(number, "colab://") {
		return r[number]
	}
	if rest, ok := strings.CutPrefix(number, pageTokenPrefix); ok {
		number = rest
	} else {
		number = strings.TrimPrefix(number, legacyPageTokenPrefix)
	}
	if len(number) > 26 {
		return nil
	}
	return r[strings.ToUpper(number)]
}

// ticketBinding ties one open ticket to its page owner or to-do assignee.
type ticketBinding struct {
	ownerID, ownerName string // one of them: a page owner's id, a to-do assignee's name
	number             string
	status             workStatus
	high               bool
	updated            int64
	key                string
}

func (b *ticketBinding) chip(count int) string {
	chip := b.status.mark() + " " + b.number
	if count > 1 {
		chip += " +" + strconv.Itoa(count-1)
	}
	return chip
}

type workSnapshot struct {
	space      string
	references workReferences
	bindings   []*ticketBinding
}

func workText(value any, maxBytes int) string {
	raw, ok := value.(string)
	if !ok || len(raw) > maxBytes {
		return ""
	}
	return strings.TrimSpace(singleLine(raw))
}

func validAnchor(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, b := range []byte(value) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_') {
			return false
		}
	}
	return true
}

// decodeWorkSnapshot is Snapshot::decode over `tmt page ls --work`.
func decodeWorkSnapshot(document any) (*workSnapshot, bool) {
	pages, ok := Path(document, "pages").([]any)
	space := workText(Path(document, "spaceId"), 128)
	if !ok || space == "" || len(pages) > workMaxPages {
		return nil, false
	}
	references := workReferences{}
	var bindings []*ticketBinding
	for _, item := range pages {
		page, _ := item.(*Object)
		if page == nil || page.Get("archived") == true {
			continue
		}
		id, _ := page.Get("pageId").(string)
		summary, _ := page.Get("summary").(*Object)
		if !canonicalIdentity(id) || summary == nil {
			continue
		}
		status, ok := decodeWorkStatus(summary.Get("status"))
		if !ok {
			continue
		}
		fields := summary.Get("fields")
		title := workText(page.Get("title"), 4096)
		if title == "" {
			title = "Untitled"
		}
		updated, ok := I64(page.Get("lastUpdateAtMs"))
		if !ok || updated < 0 || updated > 9_007_199_254_740_991 {
			updated = 0
		}
		if number := workText(page.Get("workNumber"), 64); number != "" {
			references.add(number, title, status, id, "")
			if owner, _ := Path(fields, "owner", "id").(string); canonicalIdentity(owner) && status != workDone {
				bindings = append(bindings, &ticketBinding{ownerID: owner, number: number, status: status,
					high: Path(fields, "priority") == "high", updated: updated, key: id})
			}
		} else {
			references.addAnchor(title, status, id, "", false)
		}
		if sections, ok := summary.Get("sections").([]any); ok && summary.Get("sectionsOmitted") != true && len(sections) <= 64 {
			for _, section := range sections {
				block, _ := Path(section, "id").(string)
				sectionTitle := workText(Path(section, "title"), 256)
				if validAnchor(block) && sectionTitle != "" {
					state, ok := decodeWorkStatus(Path(section, "state"))
					if !ok {
						state = workUnchecked
					}
					references.addAnchor(sectionTitle, state, id, block, false)
				}
			}
		}
		todos, _ := summary.Get("todos").([]any)
		if summary.Get("todosOmitted") == true || len(todos) > workMaxTodos {
			continue
		}
		for _, todo := range todos {
			block, _ := Path(todo, "id").(string)
			checked, isBool := Path(todo, "checked").(bool)
			if block == "" || len(block) > 128 || singleLine(block) != block || !isBool {
				continue
			}
			status := workDiscussing
			switch ask, _ := Path(todo, "ask").(string); {
			case checked:
				status = workDone
			case ask == "needs-you":
				status = workNeedsYou
			case ask == "sent" || ask == "answered":
				status = workWorking
			}
			number := workText(Path(todo, "number"), 64)
			if canonicalIdentity(block) {
				todoTitle := workText(Path(todo, "text"), 256)
				if todoTitle == "" {
					todoTitle = title
				}
				if number != "" {
					references.add(number, todoTitle, status, id, block)
				} else {
					references.addAnchor(todoTitle, status, id, block, true)
				}
			}
			owner := workText(Path(todo, "assignee"), 128)
			if number != "" && owner != "" && Path(todo, "assignee") == owner && status != workDone {
				bindings = append(bindings, &ticketBinding{ownerName: owner, number: number, status: status, updated: updated, key: id + ":" + block})
			}
		}
	}
	sort.SliceStable(bindings, func(i, j int) bool {
		a, b := bindings[i], bindings[j]
		switch {
		case a.status.rank() != b.status.rank():
			return a.status.rank() < b.status.rank()
		case a.high != b.high:
			return a.high
		case a.updated != b.updated:
			return a.updated > b.updated
		}
		return a.key < b.key
	})
	return &workSnapshot{space: space, references: references, bindings: bindings}, true
}

type workBound struct {
	binding *ticketBinding
	count   int
}

// bound is each member's first binding and how many it has; a to-do binds
// by a member name only one member has.
func (s *workSnapshot) bound(roster *OpsRoster) map[string]workBound {
	unique := map[string]string{}
	for id, member := range roster.Members {
		if _, seen := unique[member.Name]; seen {
			unique[member.Name] = ""
		} else {
			unique[member.Name] = id
		}
	}
	bound := map[string]workBound{}
	for _, binding := range s.bindings {
		id := binding.ownerID
		if binding.ownerName != "" {
			id = unique[binding.ownerName]
		} else if roster.Members[id] == nil {
			id = ""
		}
		if id != "" {
			entry := bound[id]
			if entry.binding == nil {
				entry.binding = binding
			}
			entry.count++
			bound[id] = entry
		}
	}
	return bound
}

// workState is the board's Pages read: the last snapshot and when to read.
type workState struct {
	snapshot                              *workSnapshot
	stale, pending, explicit, needsUpdate bool
	nextRead                              time.Time
}

func (w *workState) references() workReferences {
	if w.snapshot == nil {
		return nil
	}
	return w.snapshot.references
}

func (w *workState) bindings(roster *OpsRoster) map[string]workBound {
	if w.snapshot == nil || w.stale {
		return nil
	}
	return w.snapshot.bound(roster)
}

func (w *workState) request(now time.Time) bool {
	if w.pending || !w.explicit && (w.needsUpdate || !w.nextRead.IsZero() && now.Before(w.nextRead)) {
		return false
	}
	w.pending, w.explicit = true, false
	return true
}

// apply takes a read, counting the next one from its completion.
func (w *workState) apply(now time.Time, snapshot *workSnapshot, needsUpdate bool) {
	w.pending, w.nextRead, w.needsUpdate = false, now.Add(workRefreshEvery), needsUpdate
	if snapshot == nil {
		w.stale = w.snapshot != nil
		return
	}
	w.snapshot, w.stale = snapshot, false
}

// readWork is work_references.rs read: the owner list, or whether Pages
// is missing or too old for --work.
func readWork(core *Core) (*workSnapshot, bool) {
	document, success, err := core.JSONFinished([]string{"page", "ls", "--work"}, workWithin)
	if err != nil {
		return nil, false
	}
	if success {
		snapshot, _ := decodeWorkSnapshot(document)
		return snapshot, false
	}
	code, _ := Path(document, "error", "code").(string)
	message, _ := Path(document, "error", "message").(string)
	first, _, _ := strings.Cut(message, "\n")
	return nil, code == "EXTENSION_NOT_INSTALLED" || code == "COLAB_INPUT_INVALID" && first == "error: unexpected argument '--work' found"
}

// offerWorkRead reads page work on the Agents tab once a minute.
func (a *boardApp) offerWorkRead() {
	if a.tab != TabAgents || a.snapshot() == nil || a.isFramed() || !a.work.request(time.Now()) {
		return
	}
	a.submit("", func(core *Core) func(a *boardApp) {
		snapshot, needsUpdate := readWork(core)
		return func(a *boardApp) { a.work.apply(time.Now(), snapshot, needsUpdate) }
	})
}

// A refresh between opening the menu and pressing Enter must not retarget it.
func (a *boardApp) openWorkPage(target workReference) {
	current := a.work.references().get(target.number)
	if current == nil || current.page != target.page || current.block != target.block {
		a.say("This Work reference changed or became unavailable.")
		return
	}
	opener := a.linkOpener()
	if opener == nil {
		a.say("No browser here: copy the reference")
		return
	}
	a.submitBrowser("Opening Pages…", func(core *Core) (string, *SquadError) {
		link, notice, err := target.openLink(core)
		if err != nil {
			return "", newError(err.Code, singleLine(err.Message))
		}
		if err := openLink(link, opener); err != nil {
			return "", newError("SQUAD_ACTION_FAILED", err.Error())
		}
		return notice, nil
	})
}

// The extension may report a refusal on stderr, or Core may wrap it in
// the regular stdout error envelope. Both attempts share one deadline.
func openPage(core *Core, page, block string, deadline time.Time) (any, *SquadError) {
	args := []string{"page", "open", page}
	if block != "" {
		args = append(args, "--block", block)
	}
	left := time.Until(deadline)
	if left <= 0 {
		return nil, unavailable("Pages did not respond in time.")
	}
	result, err := core.finish(append(args, "--json"), nil, left, invoke.Environment{})
	if err != nil {
		return nil, err
	}
	if !result.success && len(result.stdout) == 0 {
		if failure, err := Decode(result.stderr); err == nil {
			return nil, resourceError(Obj("error", failure))
		}
	}
	return coreDocument(result)
}

func (r workReference) openLink(core *Core) (string, string, *SquadError) {
	refuse := func(reason string) (string, string, *SquadError) {
		return "", "", newError("SQUAD_ACTION_REFUSED", reason)
	}
	if !canonicalIdentity(r.page) {
		return refuse("The page ID is unavailable.")
	}
	block := r.block
	if block != "" && !validAnchor(block) {
		return refuse("The block ID is unavailable.")
	}
	deadline := time.Now().Add(workWithin)
	notice := "Opened page."
	value, err := openPage(core, r.page, block, deadline)
	if block != "" {
		notice = "Opened block."
		if err != nil {
			first, _, _ := strings.Cut(err.Message, "\n")
			legacy := err.Code == "COLAB_INPUT_INVALID" && first == "error: unexpected argument '--block' found"
			if legacy || err.Code == "COLAB_NOT_STRUCTURED" {
				block = ""
				notice = "Opened page."
				if legacy {
					notice = "Opened the page. This version cannot open a section."
				}
				value, err = openPage(core, r.page, block, deadline)
			}
		}
	}
	if err != nil {
		if err.Code == "EXTENSION_NOT_INSTALLED" {
			return "", "", newError(err.Code, "Run tmt extension install page")
		}
		return "", "", err
	}
	if Path(value, "pageId") != r.page {
		return refuse("Pages did not confirm the selected page.")
	}
	if Path(value, "running") != true {
		return refuse("Pages stopped · tmt page serve")
	}
	link, ok := Str(Path(value, "link"))
	if !ok {
		link, ok = Str(Path(value, "shortLink"))
	}
	if !ok {
		return refuse("No page link  tmt remote status")
	}
	if _, err := webLink(link); err != nil {
		return refuse("Pages did not return a valid web link.")
	}
	if block != "" {
		_, fragment, _ := strings.Cut(link, "#")
		if fragment != "anchor=block-"+block {
			return refuse("Pages did not confirm the selected block.")
		}
	}
	return link, notice, nil
}
