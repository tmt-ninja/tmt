package ops

// Selected-agent provider finals: bounded public observations, never
// request results (board/recent_responses.rs, recent_responses/timeline.rs).

import "strings"

const (
	recentMaxItems     = 50
	recentMaxTextBytes = 16_384
)

// recentItem is one captured provider final.
type recentItem struct {
	planned       int // how many bytes of the text are a plan that the board put above it
	responseID    *string
	text          string
	provider      string
	endedMS       uint64
	truncated     bool
	originalBytes uint64
	session       *string
}

// recentCoverage is Core's coverage observation, never a client policy.
type recentCoverage struct {
	olderDropped     bool
	droppedThroughMS *uint64
}

// recentCursor is one loaded cursor chain: a recent time or a timeline key.
type recentCursor struct {
	recent   *uint64
	timeline *string
}

// recentPage keeps items in capture order, oldest first.
type recentPage struct {
	timeline   *timelinePage
	items      []recentItem
	coverage   recentCoverage
	nextBefore *uint64
	capture    *bool
}

func (p *recentPage) cursor() *recentCursor {
	if p.timeline != nil {
		if p.timeline.nextBefore == nil {
			return nil
		}
		return &recentCursor{timeline: p.timeline.nextBefore}
	}
	if p.nextBefore == nil {
		return nil
	}
	return &recentCursor{recent: p.nextBefore}
}

func (p *recentPage) empty() bool {
	if p.timeline != nil {
		return len(p.timeline.entries) == 0
	}
	return len(p.items) == 0
}

type observationKind int

const (
	observationPending observationKind = iota
	observationUnavailable
	observationObserved
)

// paneObservation is the selected agent's pane output read; an observed
// page is shared by pointer, as Rust shares its Arc.
type paneObservation struct {
	kind observationKind
	page *recentPage
}

func (o paneObservation) equal(other paneObservation) bool {
	return o.kind == other.kind && o.page == other.page
}

func memberString(value *Object, field string) (*string, bool) {
	if !value.Has(field) {
		return nil, true
	}
	text, ok := Str(value.Get(field))
	if !ok {
		return nil, false
	}
	return &text, true
}

func memberU64(value *Object, field string) (*uint64, bool) {
	if !value.Has(field) {
		return nil, true
	}
	number, ok := U64(value.Get(field))
	if !ok {
		return nil, false
	}
	return &number, true
}

// parseRecent reads one responses.recent page; any malformed field refuses it.
func parseRecent(identity string, value any) *recentPage {
	object, _ := value.(*Object)
	if id, ok := Str(object.Get("identityId")); !ok || id != identity {
		return nil
	}
	values, ok := Arr(object.Get("items"))
	if !ok || len(values) > recentMaxItems {
		return nil
	}
	page := &recentPage{}
	for index := len(values) - 1; index >= 0; index-- {
		item, _ := values[index].(*Object)
		text, okText := Str(item.Get("text"))
		provider, okProvider := Str(item.Get("provider"))
		if !okText || !okProvider || len(text) > recentMaxTextBytes {
			return nil
		}
		session, okSession := memberString(item, "sessionId")
		original, okOriginal := U64(item.Get("originalBytes"))
		if !okSession || !okOriginal || original < uint64(len(text)) {
			return nil
		}
		response, okResponse := memberString(item, "responseId")
		ended, okEnded := U64(item.Get("endedMs"))
		truncated, okTruncated := Bool(item.Get("truncated"))
		if !okResponse || !okEnded || !okTruncated {
			return nil
		}
		page.items = append(page.items, recentItem{responseID: response, text: text, provider: provider, endedMS: ended,
			truncated: truncated, originalBytes: original, session: session})
	}
	coverage, _ := object.Get("coverage").(*Object)
	dropped, okDropped := Bool(coverage.Get("olderDropped"))
	through, okThrough := memberU64(coverage, "droppedThroughMs")
	next, okNext := memberU64(object, "nextBefore")
	if !okDropped || !okThrough || !okNext {
		return nil
	}
	page.coverage = recentCoverage{olderDropped: dropped, droppedThroughMS: through}
	page.nextBefore = next
	if object.Has("capture") {
		enabled, ok := Bool(Path(object.Get("capture"), "enabled"))
		if !ok {
			return nil
		}
		page.capture = &enabled
	}
	return page
}

// mergeSource is an exchange or a pane output, by index.
type mergeSource struct {
	pane  bool
	index int
}

// mergeSources keeps both sources in their own order; head times decide
// only which head comes next, and exchanges win ties.
func mergeSources(exchanges []uint64, outputs []recentItem) []mergeSource {
	exchange, output := 0, 0
	var order []mergeSource
	for exchange < len(exchanges) || output < len(outputs) {
		if exchange < len(exchanges) && (output == len(outputs) || exchanges[exchange] <= outputs[output].endedMS) {
			order = append(order, mergeSource{index: exchange})
			exchange++
		} else {
			order = append(order, mergeSource{pane: true, index: output})
			output++
		}
	}
	return order
}

// The committed conversation page (recent_responses/timeline.rs): order
// keys and cursors stay opaque.

type timelineBody struct {
	text          string
	truncated     bool
	originalBytes uint64
}

type timelineSender struct {
	identity, name *string
	// job names the schedule that sent the message, when Core says so.
	job string
}

type timelineInput struct {
	request   string
	sender    timelineSender
	uncertain bool
	body      *timelineBody
	// message is what became of it, as in a held send; nil when Core does
	// not say.
	message *Object
	// waits: no turn has it and nothing was typed yet.
	waits bool
}

type timelineKind int

const (
	timelineInputKind timelineKind = iota
	timelineFinal
	timelineReply
	timelineFailure
	timelineReview
)

type timelineAcknowledgement struct {
	identity, request string
	revision          uint64
}

type timelineEntry struct {
	id    string
	batch *string
	kind  timelineKind
	input timelineInput
	// responseID and available are a final's; request and body a reply's
	// (body shared with input); code a failure's.
	responseID string
	available  bool
	request    string
	body       *timelineBody
	code       string
	review     string // the line of an automatic review

	// atMS is when an answer or a failure was recorded, nil when Core does
	// not say.
	atMS *uint64

	acknowledgements          []timelineAcknowledgement
	acknowledgementsTruncated bool
}

type timelinePage struct {
	entries    []timelineEntry
	responses  map[string]recentItem
	coverage   recentCoverage
	capture    *bool
	nextBefore *string
	// messages: Core also told the messages that wait, and what became of each.
	messages bool
}

// filledString is a non-empty string member.
func filledString(value any) (string, bool) {
	text, ok := Str(value)
	return text, ok && text != ""
}

func optionalNonEmpty(value *Object, field string) (*string, bool) {
	if !value.Has(field) {
		return nil, true
	}
	text, ok := filledString(value.Get(field))
	if !ok {
		return nil, false
	}
	return &text, true
}

// timelineBodyOf is an entry's retained body, nil when unavailable; ok is
// false for a malformed body.
func timelineBodyOf(value *Object) (*timelineBody, bool) {
	switch availability, _ := Str(value.Get("availability")); availability {
	case "unavailable":
		for _, field := range []string{"text", "truncated", "originalBytes"} {
			if value.Has(field) {
				return nil, false
			}
		}
		return nil, true
	case "retained":
		text, okText := Str(value.Get("text"))
		original, okOriginal := U64(value.Get("originalBytes"))
		truncated, okTruncated := Bool(value.Get("truncated"))
		if !okText || !okOriginal || !okTruncated || len(text) > recentMaxTextBytes || original < uint64(len(text)) {
			return nil, false
		}
		return &timelineBody{text: text, truncated: truncated, originalBytes: original}, true
	}
	return nil, false
}

// timelineJobOf is what to call the job that sent an input: its title, or its
// number without one.
func timelineJobOf(value *Object) (string, bool) {
	if !value.Has("job") {
		return "", true
	}
	job, _ := value.Get("job").(*Object)
	display, okDisplay := filledString(job.Get("displayId"))
	title, okTitle := optionalNonEmpty(job, "title")
	if !okDisplay || !okTitle {
		return "", false
	}
	if title != nil && strings.TrimSpace(*title) != "" {
		return *title, true
	}
	return "job " + display, true
}

// messageOf is an input's message with what became of it.
func messageOf(value *Object, request string, body *timelineBody) *Object {
	if _, ok := U64(value.Get("sentAtMs")); !ok {
		return nil
	}
	text := "(message text unavailable)"
	if body != nil {
		text = body.text
	}
	return Obj("requestId", request, "preparedAtMs", value.Get("sentAtMs"), "text", text, "truncated", body == nil || body.truncated,
		"messageState", value.Get("messageState"), "keepReply", value.Get("keepReply"))
}

// sentBy is what one sender sent, in the order of the stream.
func (p *timelinePage) sentBy(sender string) []*Object {
	var sends []*Object
	for _, entry := range p.entries {
		if entry.kind == timelineInputKind && entry.input.message != nil && entry.input.sender.identity != nil && *entry.input.sender.identity == sender {
			sends = append(sends, entry.input.message)
		}
	}
	return sends
}

// parseTimeline reads one conversation.timeline page.
func parseTimeline(identity string, value any) *timelinePage {
	object, _ := value.(*Object)
	values, ok := Arr(object.Get("entries"))
	if !ok || len(values) > recentMaxItems {
		return nil
	}
	canonical := object.Clone()
	canonical.Set("items", object.Get("responses"))
	canonical.Remove("nextBefore")
	finals := parseRecent(identity, canonical)
	if finals == nil {
		return nil
	}
	page := &timelinePage{responses: map[string]recentItem{}, coverage: finals.coverage, capture: finals.capture}
	for _, item := range finals.items {
		if item.responseID == nil {
			return nil
		}
		if _, seen := page.responses[*item.responseID]; seen {
			return nil
		}
		page.responses[*item.responseID] = item
	}
	ids := map[string]bool{}
	for _, raw := range values {
		value, _ := raw.(*Object)
		id, ok := filledString(value.Get("entryId"))
		if !ok || ids[id] {
			return nil
		}
		ids[id] = true
		batch, ok := optionalNonEmpty(value, "inputBatchId")
		if !ok {
			return nil
		}
		entry := timelineEntry{id: id, batch: batch}
		if at, ok := U64(value.Get("atMs")); ok {
			entry.atMS = &at
		}
		switch kind, _ := Str(value.Get("kind")); kind {
		case "input":
			sender, isObject := value.Get("sender").(*Object)
			request, okRequest := filledString(value.Get("requestId"))
			if !isObject || !okRequest {
				return nil
			}
			senderID, okID := optionalNonEmpty(sender, "identityId")
			name, okName := optionalNonEmpty(sender, "name")
			job, okJob := timelineJobOf(value)
			delivery, _ := Str(value.Get("delivery"))
			body, okBody := timelineBodyOf(value)
			if !okJob || !okID || !okName || delivery != "delivered" && delivery != "uncertain" && delivery != "pending" || !okBody {
				return nil
			}
			entry.kind = timelineInputKind
			entry.input = timelineInput{request: request, sender: timelineSender{senderID, name, job}, uncertain: delivery == "uncertain", body: body,
				waits: delivery == "pending", message: messageOf(value, request, body)}
		case "final":
			response, okResponse := filledString(value.Get("responseId"))
			availability, _ := Str(value.Get("availability"))
			if !okResponse || availability != "retained" && availability != "unavailable" {
				return nil
			}
			if _, held := page.responses[response]; availability == "retained" && !held {
				return nil
			}
			entry.kind, entry.responseID, entry.available = timelineFinal, response, availability == "retained"
		case "reply":
			request, okRequest := filledString(value.Get("requestId"))
			body, okBody := timelineBodyOf(value)
			if !okRequest || !okBody {
				return nil
			}
			entry.kind, entry.request, entry.body = timelineReply, request, body
		case "failure":
			code, _ := Str(Path(value.Get("failure"), "code"))
			if code != "worker_error" && code != "budget_timeout" && code != "storage_error" {
				return nil
			}
			entry.kind, entry.code = timelineFailure, code
		default:
			return nil
		}
		if entry.kind == timelineFinal || entry.kind == timelineReply {
			keys, ok := Arr(value.Get("acknowledgements"))
			truncated, okTruncated := Bool(value.Get("acknowledgementsTruncated"))
			if !ok || !okTruncated || len(keys) > recentMaxItems {
				return nil
			}
			seen := map[[2]string]bool{}
			for _, raw := range keys {
				key, _ := raw.(*Object)
				identity, okIdentity := filledString(key.Get("identityId"))
				request, okRequest := filledString(key.Get("requestId"))
				revision, okRevision := U64(key.Get("revision"))
				if !okIdentity || !canonicalIdentity(identity) || !okRequest || !okRevision || seen[[2]string{identity, request}] {
					return nil
				}
				seen[[2]string{identity, request}] = true
				entry.acknowledgements = append(entry.acknowledgements, timelineAcknowledgement{identity, request, revision})
			}
			entry.acknowledgementsTruncated = truncated
		}
		page.entries = append(page.entries, entry)
	}
	next, ok := optionalNonEmpty(object, "nextBefore")
	if !ok {
		return nil
	}
	page.nextBefore = next
	return page
}
