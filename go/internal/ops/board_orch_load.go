package ops

import "time"

// Orchestration reads through Core's public API (orchestration/load.rs).

const (
	// orchRoutesPage is one routes page; a read covers orchRoutesPages.
	orchRoutesPage  = 256
	orchRoutesPages = 32
	// ownerExchanges is how many of the owner's last exchanges show.
	ownerExchanges = 4
)

type orchRead struct {
	query     orchQuery
	cursor    *uint64
	followNow bool
}

type orchObservationKind uint8

const (
	orchReady orchObservationKind = iota
	orchUnavailable
	orchFailed
)

type orchObservation struct {
	kind     orchObservationKind
	snapshot *orchSnapshot
	failure  string
}

type orchAPI func(operation string, input any) (any, *SquadError)

// ownerSaid is one of the Digest owner's last exchanges.
type ownerSaid struct {
	// sender is a request's sender; nil for the owner's own reply.
	sender, senderName *string
	text               string
}

// ownerExchangesOf is the last exchanges in a timeline page (oldest first).
func ownerExchangesOf(page *timelinePage) []ownerSaid {
	var said []ownerSaid
	for _, entry := range page.entries {
		switch entry.kind {
		case timelineInputKind:
			if entry.input.body != nil {
				said = append(said, ownerSaid{entry.input.sender.identity, entry.input.sender.name, entry.input.body.text})
			}
		case timelineReply:
			if entry.body != nil {
				said = append(said, ownerSaid{text: entry.body.text})
			}
		case timelineFinal:
			if response, ok := page.responses[entry.responseID]; ok {
				said = append(said, ownerSaid{text: response.text})
			}
		}
	}
	return said[max(len(said)-ownerExchanges, 0):]
}

func (r orchRead) complete(core *Core) orchObservation {
	observation := r.readWith(core.API)
	if observation.kind == orchReady {
		snapshot := observation.snapshot
		snapshot.ownerRead = true
		owner, err := ReadDigestOwner(core)
		if err != nil {
			snapshot.ownerErr = &err.Message
			return observation
		}
		snapshot.owner = owner
		if owner != nil && owner.Owner != nil {
			read := answerRead{key: conversationKey{agent: owner.Owner.ID}}
			call := func(operation string, input *Object) any {
				value, err := core.API(operation, input)
				if err != nil {
					return nil
				}
				return value
			}
			if page := read.read(call); page.kind == observationObserved && page.page != nil && page.page.timeline != nil {
				snapshot.ownerTalk = ownerExchangesOf(page.page.timeline)
			}
		}
	}
	return observation
}

// sending is the routes pages and the talks view for the same members. An
// older Core refuses an unknown view: not available, never an error.
func (r orchRead) sending(api orchAPI) (orchSending, string) {
	var sending orchSending
	view := func(name string, after *string) *Object {
		input := Obj("view", name, "limit", Num(orchRoutesPage))
		if r.query.member != "" {
			input.Set("memberQuery", r.query.member)
		}
		if name == "routes" && !r.followNow {
			input.Set("atMs", Num(r.query.atMS))
		}
		if after != nil {
			input.Set("after", *after)
		}
		return input
	}
	unknownView := func(err *SquadError) bool { return err.Code == "ORCH_INPUT_INVALID" }
	routes := map[orchPair]orchRoute{}
	available := true
	var after *string
	for page := range orchRoutesPages {
		value, err := api("orchestration.read", view("routes", after))
		if err != nil {
			if page == 0 && unknownView(err) {
				available = false
				break
			}
			// More selected members than one matrix covers: say so, show none.
			if err.Code == "ORCH_LIMIT" {
				sending.truncated = true
				break
			}
			return sending, err.Message
		}
		rows, ok := Arr(Path(value, "routes"))
		if !ok {
			return sending, "Invalid Orchestration routes."
		}
		for _, row := range rows {
			key, route, ok := readOrchRoute(row)
			if !ok {
				return sending, "Invalid Orchestration route."
			}
			routes[key] = route
		}
		after = orchOptText(Path(value, "nextAfter"))
		if after == nil {
			break
		}
		sending.truncated = page+1 == orchRoutesPages
	}
	if available {
		sending.routes = routes
	}
	after = nil
	var pairs []orchTalkPair
	for page := range orchRoutesPages {
		value, err := api("orchestration.read", view("talks", after))
		if err != nil {
			if page == 0 && unknownView(err) {
				return sending, ""
			}
			return sending, err.Message
		}
		if page == 0 {
			if leads, ok := Arr(Path(value, "leads")); ok {
				sending.leadsRead = true
				for _, row := range leads {
					retired, ok := Bool(Path(row, "retired"))
					if id, idOK := Str(Path(row, "identityId")); ok && !retired && idOK {
						sending.leads = append(sending.leads, id)
					}
				}
			}
		}
		rows, ok := Arr(Path(value, "pairs"))
		if !ok {
			return sending, "Invalid Orchestration talks."
		}
		for _, row := range rows {
			pair, ok := readOrchTalkPair(row)
			if !ok {
				return sending, "Invalid Orchestration talk pair."
			}
			pairs = append(pairs, pair)
		}
		after = orchOptText(Path(value, "nextAfter"))
		if after == nil {
			break
		}
		sending.talksTruncated = page+1 == orchRoutesPages
	}
	sending.talks, sending.talksRead = pairs, true
	return sending, ""
}

func (r orchRead) readWith(api orchAPI) orchObservation {
	capabilities, err := api("capabilities", Obj())
	if err != nil {
		if err.Code == "API_INPUT_INVALID" {
			return orchObservation{kind: orchUnavailable}
		}
		return orchObservation{kind: orchFailed, failure: err.Message}
	}
	operations, ok := Arr(Path(capabilities, "operations"))
	if !ok {
		return orchObservation{kind: orchFailed, failure: "Invalid Core capability observation."}
	}
	supports := func(operation string) bool {
		for _, op := range operations {
			if op == operation {
				return true
			}
		}
		return false
	}
	if !supports("orchestration.read") {
		return orchObservation{kind: orchUnavailable}
	}
	value, err := api("orchestration.read", r.query.input())
	if err != nil {
		return orchObservation{kind: orchFailed, failure: err.Message}
	}
	document, failure := decodeOrchOverview(value)
	if failure != "" {
		return orchObservation{kind: orchFailed, failure: failure}
	}
	sending, failure := r.sending(api)
	if failure != "" {
		return orchObservation{kind: orchFailed, failure: failure}
	}
	// A failed jobs read stays in the Jobs section.
	var jobs orchJobs
	switch listed, failure := readCronJobRows(api); {
	case failure != "":
		jobs.failed = failure
	case listed == nil:
		jobs.unavailable = true
	default:
		jobs.listed = listed
	}
	snapshot, failure := newOrchSnapshot(document, sending, supports("orchestration.write"), jobs)
	if failure != "" {
		return orchObservation{kind: orchFailed, failure: failure}
	}
	return orchObservation{kind: orchReady, snapshot: snapshot}
}

func (r orchRead) equal(o orchRead) bool {
	return r.query.equal(o.query) && r.followNow == o.followNow && sameCursor(r.cursor, o.cursor)
}

// orchReadJob is the Activity tab's read on the read lane (app.rs
// selected_read): asked again when the read changes or a view arrives.
func (a *boardApp) orchReadJob(now time.Time) (LaneJob, bool) {
	if a.tab != TabActivity || a.flow.open || a.snapshot() == nil || a.unreadOverlay != nil {
		return LaneJob{}, false
	}
	a.orch.tick(uint64(now.UnixMilli()))
	read := a.orch.read()
	if a.orch.requested != nil && a.orch.requested.equal(read) {
		return LaneJob{}, false
	}
	a.orch.requested = &read
	return LaneJob{work: func(core *Core) func(a *boardApp) {
		observation := read.complete(core)
		return func(a *boardApp) {
			// The user may have switched tabs while the read was running.
			// Keep the current result, but never supersede a newer request.
			if a.orch.requested != &read {
				return
			}
			if !a.orch.read().equal(read) {
				a.orch.requested = nil
				return
			}
			a.orch.apply(read, observation)
		}
	}}, true
}
