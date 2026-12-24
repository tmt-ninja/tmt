package ops

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

// Local unread marks (unread/local.rs): answers the viewer marked unread
// again, kept per viewer in the Ops cache. Changes project at once and
// publish on the action lane in order; a failure stops publication until
// the next explicit change.

const (
	maxUnreadMarks  = 500
	maxUnreadBytes  = 1024 * 1024
	localUnreadText = "Press r on the answer again, or repeat Mark all read."
)

type markKey struct{ member, request string }

type unreadMarks map[markKey]unreadAnswer

func keyOfMark(answer unreadAnswer) markKey { return markKey{answer.member, answer.request} }

// fresher: a newer revision, or the same one with its kind now known.
func fresher(next, held unreadAnswer) bool {
	return next.revision > held.revision || next.revision == held.revision && held.kind == answerUnknown && next.kind != answerUnknown
}

func decodeMarks(actor string, bytes []byte) (unreadMarks, error) {
	marks := unreadMarks{}
	if bytes == nil {
		return marks, nil
	}
	value, err := Decode(bytes)
	if err != nil {
		return nil, err
	}
	version, _ := U64(Path(value, "version"))
	if owner, _ := Str(Path(value, "actor")); version != 1 || owner != actor {
		return nil, errors.New("Local unread cache has a different viewer or version")
	}
	items, ok := Arr(Path(value, "marks"))
	if !ok || len(items) > maxUnreadMarks {
		return nil, errors.New("Local unread cache has invalid marks")
	}
	requests := map[string]bool{}
	for _, item := range items {
		request, _ := Str(Path(item, "request"))
		if request == "" || len(request) > 256 {
			return nil, errors.New("Invalid local unread request")
		}
		member, _ := Str(Path(item, "member"))
		if !uuidLike(member) {
			return nil, errors.New("Invalid local unread member")
		}
		revision, ok := unreadTimestamp(Path(item, "revision"))
		if !ok {
			return nil, errors.New("Invalid local unread revision")
		}
		at, ok := unreadTimestamp(Path(item, "answeredAtMs"))
		if !ok {
			return nil, errors.New("Invalid local unread time")
		}
		kind, known := map[string]answerKind{"final": answerFinal, "turn": answerTurn, "unknown": answerUnknown}[stringOf(Path(item, "kind"))]
		if !known {
			return nil, errors.New("Invalid local unread kind")
		}
		if requests[request] {
			return nil, errors.New("Duplicate local unread request")
		}
		requests[request] = true
		answer := unreadAnswer{request: request, member: member, revision: revision, answeredAtMS: at, kind: kind}
		marks[keyOfMark(answer)] = answer
	}
	return marks, nil
}

func stringOf(value any) string {
	text, _ := Str(value)
	return text
}

func (m unreadMarks) sortedKeys() []markKey {
	return slices.SortedFunc(maps.Keys(m), func(a, b markKey) int {
		if a.member != b.member {
			return compareStrings(a.member, b.member)
		}
		return compareStrings(a.request, b.request)
	})
}

func (m unreadMarks) bytes(actor string) []byte {
	var items []any
	for _, key := range m.sortedKeys() {
		answer := m[key]
		kind := map[answerKind]string{answerFinal: "final", answerTurn: "turn", answerUnknown: "unknown"}[answer.kind]
		items = append(items, Obj("member", answer.member, "request", answer.request, "revision", Num(answer.revision),
			"answeredAtMs", Num(answer.answeredAtMS), "kind", kind))
	}
	if items == nil {
		items = []any{}
	}
	return []byte(Encode(Obj("version", Num(1), "actor", actor, "marks", items)))
}

type markChangeKind int

const (
	markPut markChangeKind = iota
	markRemove
	markRefresh
)

type markChange struct {
	kind    markChangeKind
	answers []unreadAnswer
}

func (m unreadMarks) apply(change markChange) error {
	for _, answer := range change.answers {
		key := keyOfMark(answer)
		held, ok := m[key]
		switch change.kind {
		case markPut:
			if !ok && len(m) >= maxUnreadMarks {
				return errors.New("500 marks full; read one.")
			}
			if !ok || fresher(answer, held) {
				m[key] = answer
			}
		case markRemove:
			if ok && held.revision <= answer.revision {
				delete(m, key)
			}
		case markRefresh:
			if ok && fresher(answer, held) {
				m[key] = answer
			}
		}
	}
	return nil
}

type localViewer struct {
	saved, shown   unreadMarks
	pending        []markChange
	loaded, queued bool
	failed         string
	reading        map[string]uint64
}

func (v *localViewer) project() {
	v.shown = maps.Clone(v.saved)
	if v.shown == nil {
		v.shown = unreadMarks{}
	}
	for _, change := range v.pending {
		_ = v.shown.apply(change)
	}
}

// unreadLocal is every viewer's marks; started once the board runs.
type unreadLocal struct {
	viewers map[string]*localViewer
	started bool
}

func (l *unreadLocal) viewer(actor string) *localViewer {
	if l.viewers == nil {
		l.viewers = map[string]*localViewer{}
	}
	viewer := l.viewers[actor]
	if viewer == nil {
		viewer = &localViewer{saved: unreadMarks{}, shown: unreadMarks{}}
		l.viewers[actor] = viewer
	}
	return viewer
}

func (l *unreadLocal) hasMarks(actor string) bool {
	viewer := l.viewers[actor]
	return viewer != nil && len(viewer.shown) > 0
}

func (l *unreadLocal) contains(actor string, answer unreadAnswer) bool {
	viewer := l.viewers[actor]
	if viewer == nil {
		return false
	}
	_, ok := viewer.shown[keyOfMark(answer)]
	return ok
}

func (l *unreadLocal) answers(actor, member string) []unreadAnswer {
	viewer := l.viewers[actor]
	if viewer == nil {
		return nil
	}
	var answers []unreadAnswer
	for _, key := range viewer.shown.sortedKeys() {
		if key.member == member {
			answers = append(answers, viewer.shown[key])
		}
	}
	return answers
}

func (l *unreadLocal) members(actor string) []string {
	viewer := l.viewers[actor]
	if viewer == nil {
		return nil
	}
	seen := map[string]bool{}
	for key := range viewer.shown {
		seen[key.member] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

func (l *unreadLocal) change(actor string, change markChange) error {
	viewer := l.viewer(actor)
	if len(viewer.pending) >= maxUnreadMarks*2 {
		return errors.New("Wait for the pending local unread changes, then retry.")
	}
	if err := viewer.shown.apply(change); err != nil {
		return err
	}
	viewer.pending = append(viewer.pending, change)
	viewer.failed = ""
	return nil
}

func (l *unreadLocal) mark(actor string, answer unreadAnswer) error {
	return l.change(actor, markChange{markPut, []unreadAnswer{answer}})
}

func (l *unreadLocal) remove(actor string, answers []unreadAnswer) error {
	answers = slices.DeleteFunc(answers, func(answer unreadAnswer) bool { return !l.contains(actor, answer) })
	if len(answers) == 0 {
		return nil
	}
	return l.change(actor, markChange{markRemove, answers})
}

// readAfterAck: the mark goes once its explicit read is acknowledged.
func (l *unreadLocal) readAfterAck(actor string, answer unreadAnswer) {
	viewer := l.viewer(actor)
	if viewer.reading == nil {
		viewer.reading = map[string]uint64{}
	}
	viewer.reading[answer.request] = answer.revision
}

func (l *unreadLocal) completed(completed ackCompleted) error {
	viewer := l.viewers[completed.actor]
	if viewer == nil {
		return nil
	}
	var removed []unreadAnswer
	for _, item := range completed.items {
		revision, reading := viewer.reading[item.answer.request]
		explicit := reading && revision == item.answer.revision
		if item.outcome.kind == ackNotFound || item.outcome.kind == ackAcknowledged && explicit {
			removed = append(removed, item.answer)
		}
		if explicit {
			delete(viewer.reading, item.answer.request)
		}
	}
	return l.remove(completed.actor, removed)
}

// observe refreshes marks a newer page revised.
func (l *unreadLocal) observe(page *unreadPage) {
	viewer := l.viewers[page.actor]
	if viewer == nil || len(viewer.shown) == 0 {
		return
	}
	var changed []unreadAnswer
	for _, member := range slices.Sorted(maps.Keys(page.replies)) {
		for _, answer := range page.replies[member] {
			if held, ok := viewer.shown[keyOfMark(answer)]; ok && fresher(answer, held) {
				changed = append(changed, answer)
			}
		}
	}
	if len(changed) > 0 {
		_ = l.change(page.actor, markChange{markRefresh, changed})
	}
}

// offer is the next publication: pending changes, or the viewer's first
// load once the board started.
func (l *unreadLocal) offer(actor *string) (string, []markChange, bool) {
	if actor != nil {
		l.viewer(*actor)
	}
	for _, id := range slices.Sorted(maps.Keys(l.viewers)) {
		viewer := l.viewers[id]
		if viewer.queued || viewer.failed != "" {
			continue
		}
		if len(viewer.pending) > 0 || !viewer.loaded && l.started && actor != nil && *actor == id {
			viewer.queued = true
			return id, slices.Clone(viewer.pending), true
		}
	}
	return "", nil, false
}

// settle adopts one publication's outcome.
func (l *unreadLocal) settle(actor string, changes []markChange, marks unreadMarks, err error) string {
	viewer := l.viewer(actor)
	viewer.pending = viewer.pending[len(changes):]
	if err == nil {
		viewer.saved, viewer.loaded = marks, true
	} else {
		viewer.failed = err.Error()
	}
	viewer.queued = false
	viewer.project()
	if err != nil {
		return "Local unread update failed: " + err.Error() + " " + localUnreadText
	}
	return ""
}

// finish publishes, after the lanes joined, what is still pending; false when
// a change was lost. The board already told of one that failed before.
func (l *unreadLocal) finish() bool {
	saved := true
	for _, viewer := range l.viewers {
		viewer.queued = false
	}
	for {
		id, changes, ok := l.offer(nil)
		if !ok {
			return saved
		}
		marks, err := publishMarks(id, changes)
		saved = l.settle(id, changes, marks, err) == "" && saved
	}
}

// unreadDocument is one viewer's file in the Ops cache.
func unreadDocument(actor, name string) (*extstate.Document, error) {
	root := cacheDirectory("unread")
	if root == "" {
		return nil, errors.New("No Ops cache directory")
	}
	if !uuidLike(actor) {
		return nil, errors.New("Invalid local unread viewer")
	}
	return extstate.New(root, filepath.Join(root, name), maxUnreadBytes, localUnreadText)
}

// publishMarks reads, or applies changes to, the viewer's cache file.
func publishMarks(actor string, changes []markChange) (unreadMarks, error) {
	document, err := unreadDocument(actor, actor+".json")
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		bytes, err := document.Read()
		if err != nil {
			return nil, err
		}
		return decodeMarks(actor, bytes)
	}
	if err := os.MkdirAll(cacheDirectory("unread"), 0o700); err != nil {
		return nil, err
	}
	var published unreadMarks
	err = document.Update(context.Background(), func(current []byte) ([]byte, error) {
		marks, err := decodeMarks(actor, current)
		if err != nil {
			return nil, err
		}
		for _, change := range changes {
			if err := marks.apply(change); err != nil {
				return nil, err
			}
		}
		published = marks
		return marks.bytes(actor), nil
	})
	return published, err
}

// offerLocalUnread queues the next marks publication on the action lane.
func (a *boardApp) offerLocalUnread() {
	var actor *string
	if a.view != nil {
		actor = a.view.meID
	}
	id, changes, ok := a.unread.local.offer(actor)
	if !ok {
		return
	}
	a.submit("", func(*Core) func(*boardApp) {
		marks, err := publishMarks(id, changes)
		return func(a *boardApp) {
			if failure := a.unread.local.settle(id, changes, marks, err); failure != "" {
				a.notice = &boardNotice{text: failure, failed: true}
			}
		}
	})
}
