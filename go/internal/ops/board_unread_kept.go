package ops

import (
	"context"
	"maps"
	"os"
	"slices"
)

// Kept reads: the read marks that Core had not taken when a board ended, per
// viewer in the Ops cache. The next board of that viewer takes them over and
// writes them. Losing them only leaves messages unread.

// keptWalk is older answers of these members, from one page cursor on.
type keptWalk struct {
	members map[string]bool
	before  any
}

// keptReads are one viewer's reads. explicit holds the requests whose manual
// unread mark goes with the read.
type keptReads struct {
	answers  map[string]unreadAnswer
	explicit map[string]bool
	walks    []keptWalk
	bodies   []answerBody
}

func (k keptReads) empty() bool { return len(k.answers)+len(k.walks)+len(k.bodies) == 0 }

func keptReadsName(actor string) string { return actor + "-reads.json" }

var keptKinds = map[answerKind]string{answerFinal: "final", answerTurn: "turn", answerUnknown: "unknown"}

func keptKind(value any) answerKind {
	for kind, name := range keptKinds {
		if name == stringOf(value) {
			return kind
		}
	}
	return answerUnknown
}

func (k keptReads) bytes(actor string) []byte {
	answers, walks, bodies := []any{}, []any{}, []any{}
	for _, request := range slices.Sorted(maps.Keys(k.answers)) {
		answer := k.answers[request]
		answers = append(answers, Obj("member", answer.member, "request", request, "revision", Num(answer.revision),
			"answeredAtMs", Num(answer.answeredAtMS), "kind", keptKinds[answer.kind], "explicit", k.explicit[request]))
	}
	for _, walk := range k.walks {
		members := []any{}
		for _, member := range slices.Sorted(maps.Keys(walk.members)) {
			members = append(members, member)
		}
		walks = append(walks, Obj("members", members, "before", walk.before))
	}
	for _, body := range k.bodies {
		bodies = append(bodies, Obj("member", body.member, "request", body.request, "answeredAtMs", Num(*body.atMS), "kind", keptKinds[body.kind]))
	}
	return []byte(Encode(Obj("version", Num(1), "actor", actor, "answers", answers, "walks", walks, "bodies", bodies)))
}

// decodeKeptReads skips what it cannot read: such a message stays unread, and
// a damaged file never stops the next one from being kept.
func decodeKeptReads(actor string, bytes []byte) keptReads {
	kept := keptReads{answers: map[string]unreadAnswer{}, explicit: map[string]bool{}}
	value, err := Decode(bytes)
	if version, _ := U64(Path(value, "version")); err != nil || version != 1 || stringOf(Path(value, "actor")) != actor {
		return kept
	}
	items := func(name string) []any { list, _ := Arr(Path(value, name)); return list }
	for _, item := range items("answers") {
		answer := unreadAnswer{request: stringOf(Path(item, "request")), member: stringOf(Path(item, "member")), kind: keptKind(Path(item, "kind"))}
		var okRevision, okAt bool
		answer.revision, okRevision = unreadTimestamp(Path(item, "revision"))
		answer.answeredAtMS, okAt = U64(Path(item, "answeredAtMs"))
		if answer.request == "" || !uuidLike(answer.member) || !okRevision || !okAt {
			continue
		}
		kept.answers[answer.request] = answer
		if explicit, _ := Path(item, "explicit").(bool); explicit {
			kept.explicit[answer.request] = true
		}
	}
	for _, item := range items("walks") {
		walk := keptWalk{members: map[string]bool{}, before: Path(item, "before")}
		members, _ := Arr(Path(item, "members"))
		for _, member := range members {
			if id := stringOf(member); uuidLike(id) {
				walk.members[id] = true
			}
		}
		// Without its cursor a walk would also take answers that came later.
		if _, ok := unreadTimestamp(Path(walk.before, "answeredAtMs")); ok && stringOf(Path(walk.before, "requestId")) != "" && len(walk.members) > 0 {
			kept.walks = append(kept.walks, walk)
		}
	}
	for _, item := range items("bodies") {
		at, ok := unreadTimestamp(Path(item, "answeredAtMs"))
		body := answerBody{actor: actor, member: stringOf(Path(item, "member")), request: stringOf(Path(item, "request")), kind: keptKind(Path(item, "kind")), atMS: &at}
		if ok && body.request != "" && uuidLike(body.member) {
			kept.bodies = append(kept.bodies, body)
		}
	}
	return kept
}

// add joins more, which another board may have kept beside these.
func (k *keptReads) add(more keptReads) {
	for request, answer := range more.answers {
		if held, ok := k.answers[request]; !ok || answer.revision >= held.revision {
			// One board may have cleared the manual mark and the other only
			// shown the same answer. A later answer keeps its own.
			k.explicit[request] = more.explicit[request] || ok && answer.revision == held.revision && k.explicit[request]
			k.answers[request] = answer
		}
	}
	for _, walk := range more.walks {
		index := slices.IndexFunc(k.walks, func(held keptWalk) bool { return maps.Equal(held.members, walk.members) })
		switch {
		case index < 0:
			k.walks = append(k.walks, walk)
		case cursorBefore(k.walks[index].before, walk.before):
			k.walks[index] = walk
		}
	}
	for _, body := range more.bodies {
		if !slices.ContainsFunc(k.bodies, body.equal) {
			k.bodies = append(k.bodies, body)
		}
	}
}

// pendingReads is what the writer still holds, by viewer. Watermarks that
// migrate stay in the configuration until they are done.
func (a *boardApp) pendingReads() map[string]keptReads {
	pending := map[string]keptReads{}
	of := func(actor string) keptReads {
		if _, ok := pending[actor]; !ok {
			pending[actor] = keptReads{answers: map[string]unreadAnswer{}, explicit: map[string]bool{}}
		}
		return pending[actor]
	}
	for key, answer := range a.unread.writer.updates {
		kept := of(key.actor)
		kept.answers[key.request] = answer
		if viewer := a.unread.local.viewers[key.actor]; viewer != nil && viewer.reading[key.request] == answer.revision {
			kept.explicit[key.request] = true
		}
	}
	for _, walk := range a.unread.writer.walks {
		kept := of(walk.actor)
		switch walk.kind {
		case goalMembers:
			kept.walks = append(kept.walks, keptWalk{walk.members, walk.before})
		case goalBody:
			kept.bodies = append(kept.bodies, walk.body)
		}
		pending[walk.actor] = kept
	}
	return pending
}

// keepReads stores what is pending for the next board; false when it could not.
func (a *boardApp) keepReads() bool {
	saved := true
	for actor, more := range a.pendingReads() {
		if !more.empty() {
			saved = updateKeptReads(actor, func(kept *keptReads) { kept.add(more) }) == nil && saved
		}
	}
	return saved
}

func updateKeptReads(actor string, change func(*keptReads)) error {
	document, err := unreadDocument(actor, keptReadsName(actor))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cacheDirectory("unread"), 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), ackFinishWithin)
	defer cancel()
	return document.Update(ctx, func(current []byte) ([]byte, error) {
		kept := decodeKeptReads(actor, current)
		change(&kept)
		return kept.bytes(actor), nil
	})
}

// takeKeptReads empties the viewer's file and returns what it held, so that
// one board writes it.
func takeKeptReads(actor string) keptReads {
	document, err := unreadDocument(actor, keptReadsName(actor))
	if err != nil {
		return keptReads{}
	}
	if current, err := document.Read(); err != nil || decodeKeptReads(actor, current).empty() {
		return keptReads{}
	}
	var taken keptReads
	if err := updateKeptReads(actor, func(kept *keptReads) {
		taken = *kept
		*kept = keptReads{}
	}); err != nil {
		return keptReads{}
	}
	return taken
}

// recallReads takes over, once per viewer, what an earlier board kept. It
// follows the first load of the viewer's manual marks on the same lane.
func (a *boardApp) recallReads() {
	if !a.unread.local.started || a.view == nil || a.view.meID == nil {
		return
	}
	actor := *a.view.meID
	if _, asked := a.unread.recalled[actor]; asked {
		return
	}
	if a.unread.recalled == nil {
		a.unread.recalled = map[string]*keptReads{}
	}
	kept := &keptReads{}
	a.unread.recalled[actor] = kept
	a.submit("", func(*Core) func(*boardApp) {
		*kept = takeKeptReads(actor)
		return func(a *boardApp) { a.admitKeptReads(actor) }
	})
}

// admitKeptReads hands the writer what a finished recall took, once.
func (a *boardApp) admitKeptReads(actor string) {
	kept := a.unread.recalled[actor]
	for request, answer := range kept.answers {
		if kept.explicit[request] {
			a.unread.local.readAfterAck(actor, answer)
		}
		a.unread.writer.seen(actor, answer)
	}
	for _, walk := range kept.walks {
		a.unread.writer.walk(answerWalk{actor: actor, kind: goalMembers, members: walk.members, before: walk.before})
	}
	for _, body := range kept.bodies {
		a.unread.writer.body(body)
	}
	*kept = keptReads{}
}
