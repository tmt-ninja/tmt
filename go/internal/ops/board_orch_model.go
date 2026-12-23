package ops

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Typed observations of Core's orchestration API (orchestration/model.rs).
// No schedule or policy resolution lives here.

const orchSafeInteger = 9_007_199_254_740_991

type orchQuery struct {
	days   uint8
	atMS   uint64
	plan   *string
	member string
}

func newOrchQuery(nowMS uint64) orchQuery { return orchQuery{days: 1, atMS: nowMS} }

func (q orchQuery) input() *Object {
	value := Obj("view", "overview", "rangeDays", Num(q.days), "atMs", Num(q.atMS))
	if q.plan != nil {
		value.Set("plan", *q.plan)
	}
	if q.member != "" {
		value.Set("memberQuery", q.member)
	}
	return value
}

type orchBounds struct{ startMS, endMS uint64 }

func readOrchBounds(v any) (orchBounds, bool) {
	start, ok1 := U64(Path(v, "startMs"))
	end, ok2 := U64(Path(v, "endMs"))
	return orchBounds{start, end}, ok1 && ok2
}

type orchSource struct {
	kind     string
	planID   *string
	revision uint64
	slot     *orchBounds
	// defaulted: Core's marker that this is the built-in default.
	defaulted bool
}

// optionalString is a nullable string member: (value, well-formed).
func orchOptionalString(v any) (*string, bool) {
	switch value := v.(type) {
	case nil:
		return nil, true
	case string:
		return &value, true
	}
	return nil, false
}

func readOrchSource(v any) (orchSource, bool) {
	// The member marker is checked on the wire; the board names sources only.
	if _, ok := orchOptionalString(Path(v, "identityId")); !ok {
		return orchSource{}, false
	}
	defaulted, ok1 := Bool(Path(v, "defaulted"))
	kind, ok2 := Str(Path(v, "kind"))
	plan, ok3 := orchOptionalString(Path(v, "planId"))
	revision, ok4 := U64(Path(v, "revision"))
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return orchSource{}, false
	}
	source := orchSource{kind: kind, planID: plan, revision: revision, defaulted: defaulted}
	if slot := Path(v, "slot"); slot != nil {
		bounds, ok := readOrchBounds(slot)
		if !ok {
			return orchSource{}, false
		}
		source.slot = &bounds
	}
	return source, true
}

type orchReceivingMode uint8

const (
	receivingDirect orchReceivingMode = iota
	receivingAuto
	receivingBatch
	receivingUrgent
	receivingHold
)

type orchReceiving struct {
	mode       orchReceivingMode
	intervalMS uint64
}

func (r orchReceiving) label() string {
	switch r.mode {
	case receivingDirect:
		return "direct"
	case receivingAuto:
		return "auto"
	case receivingUrgent:
		return "urgent only"
	case receivingHold:
		return "hold all"
	}
	value, unit := r.intervalMS, "ms"
	switch {
	case r.intervalMS%3_600_000 == 0:
		value, unit = r.intervalMS/3_600_000, "h"
	case r.intervalMS%60_000 == 0:
		value, unit = r.intervalMS/60_000, "m"
	case r.intervalMS%1_000 == 0:
		value, unit = r.intervalMS/1_000, "s"
	}
	return fmt.Sprintf("batch %d%s", value, unit)
}

// readOrchReceiving: (nil, true) for null.
func readOrchReceiving(v any) (*orchReceiving, bool) {
	if v == nil {
		return nil, true
	}
	mode, ok := Str(Path(v, "mode"))
	if !ok {
		return nil, false
	}
	switch mode {
	case "direct":
		return &orchReceiving{mode: receivingDirect}, true
	case "auto":
		return &orchReceiving{mode: receivingAuto}, true
	case "urgent":
		return &orchReceiving{mode: receivingUrgent}, true
	case "hold":
		return &orchReceiving{mode: receivingHold}, true
	case "batch":
		interval, ok := U64(Path(v, "intervalMs"))
		return &orchReceiving{mode: receivingBatch, intervalMS: interval}, ok
	}
	return nil, false
}

type orchText struct {
	value  string
	source orchSource
}

type orchLimit struct {
	value  *uint32
	source orchSource
}

type orchReceivingField struct {
	value, proposed *orchReceiving
	available       bool
	source          orchSource
}

type orchEffective struct {
	state, sending, routine orchText
	receiving               orchReceivingField
	talkLimit               orchLimit
}

func (e orchEffective) sources() []orchSource {
	return []orchSource{e.state.source, e.receiving.source, e.sending.source, e.routine.source, e.talkLimit.source}
}

type orchMember struct {
	identityID, name string
	effective        orchEffective
	activePlans      []string
	nextChangeAtMS   *uint64
}

func orchStrings(v any) ([]string, bool) {
	items, ok := Arr(v)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := Str(item)
		if !ok {
			return nil, false
		}
		out = append(out, text)
	}
	return out, true
}

func orchHasKey(v any, key string) bool {
	object, ok := v.(*Object)
	return ok && slices.Contains(object.keys, key)
}

func readOrchMember(v any) (orchMember, bool) {
	e := Path(v, "effective")
	// Every field must carry a `value` key: absence is malformed, never a
	// default.
	text := func(name string) (orchText, bool) {
		if !orchHasKey(Path(e, name), "value") {
			return orchText{}, false
		}
		value, ok := Str(Path(e, name, "value"))
		source, ok2 := readOrchSource(Path(e, name, "source"))
		return orchText{value, source}, ok && ok2
	}
	var member orchMember
	var ok bool
	if member.effective.state, ok = text("state"); !ok {
		return member, false
	}
	if member.effective.sending, ok = text("sending"); !ok {
		return member, false
	}
	if member.effective.routine, ok = text("routine"); !ok {
		return member, false
	}
	receiving := Path(e, "receiving")
	if !orchHasKey(receiving, "value") {
		return member, false
	}
	field := &member.effective.receiving
	if field.value, ok = readOrchReceiving(Path(receiving, "value")); !ok {
		return member, false
	}
	if orchHasKey(receiving, "proposedValue") {
		if field.proposed, ok = readOrchReceiving(Path(receiving, "proposedValue")); !ok {
			return member, false
		}
	}
	if field.available, ok = Bool(Path(receiving, "available")); !ok {
		return member, false
	}
	if field.source, ok = readOrchSource(Path(receiving, "source")); !ok {
		return member, false
	}
	limit := Path(e, "talkLimit")
	if !orchHasKey(limit, "value") {
		return member, false
	}
	if value := Path(limit, "value"); value != nil {
		n, ok := U64(value)
		if !ok || n > 0xffff_ffff {
			return member, false
		}
		v32 := uint32(n)
		member.effective.talkLimit.value = &v32
	}
	if member.effective.talkLimit.source, ok = readOrchSource(Path(limit, "source")); !ok {
		return member, false
	}
	id, ok1 := Str(Path(v, "identityId"))
	name, ok2 := Str(Path(v, "name"))
	plans, ok3 := orchStrings(Path(v, "activePlans"))
	if !ok1 || !ok2 || !ok3 {
		return member, false
	}
	member.identityID, member.name, member.activePlans = id, name, plans
	if next := Path(v, "nextChangeAtMs"); next != nil {
		n, ok := U64(next)
		if !ok {
			return member, false
		}
		member.nextChangeAtMS = &n
	}
	return member, true
}

type orchInterval struct {
	startMS, endMS uint64
	planIDs        []string
}

type orchOverview struct {
	schemaVersion                            uint64
	configurationRevision, receivingRevision uint64
	observedAtMS, atMS                       uint64
	timeZone                                 string
	rangeBounds                              orchBounds
	plans                                    []any
	members                                  []orchMember
	timeline                                 []orchInterval
}

func decodeOrchOverview(value any) (*orchOverview, string) {
	// Missing nullable values must not turn malformed replies into
	// unlimited or direct.
	document, ok := readOrchOverview(value)
	if !ok {
		return nil, "Invalid Orchestration observation."
	}
	if err := document.validate(); err != "" {
		return nil, err
	}
	return document, ""
}

func readOrchOverview(v any) (*orchOverview, bool) {
	d := &orchOverview{}
	var oks [8]bool
	d.schemaVersion, oks[0] = U64(Path(v, "schemaVersion"))
	d.configurationRevision, oks[1] = U64(Path(v, "configurationRevision"))
	d.receivingRevision, oks[2] = U64(Path(v, "receivingRevision"))
	d.observedAtMS, oks[3] = U64(Path(v, "observedAtMs"))
	d.atMS, oks[4] = U64(Path(v, "atMs"))
	d.timeZone, oks[5] = Str(Path(v, "timeZone"))
	d.rangeBounds, oks[6] = readOrchBounds(Path(v, "range"))
	d.plans, oks[7] = Arr(Path(v, "plans"))
	if slices.Contains(oks[:], false) || d.schemaVersion > 255 {
		return nil, false
	}
	members, ok := Arr(Path(v, "members"))
	if !ok {
		return nil, false
	}
	for _, row := range members {
		member, ok := readOrchMember(row)
		if !ok {
			return nil, false
		}
		d.members = append(d.members, member)
	}
	timeline, ok := Arr(Path(v, "timeline"))
	if !ok {
		return nil, false
	}
	for _, row := range timeline {
		start, ok1 := U64(Path(row, "startMs"))
		end, ok2 := U64(Path(row, "endMs"))
		plans, ok3 := orchStrings(Path(row, "planIds"))
		if !ok1 || !ok2 || !ok3 {
			return nil, false
		}
		d.timeline = append(d.timeline, orchInterval{start, end, plans})
	}
	return d, true
}

func (d *orchOverview) validate() string {
	validBounds := func(b orchBounds) bool { return b.startMS < b.endMS && b.endMS <= orchSafeInteger }
	if d.schemaVersion != 1 || d.configurationRevision > orchSafeInteger || d.receivingRevision > orchSafeInteger ||
		d.observedAtMS > orchSafeInteger || d.atMS > orchSafeInteger || d.timeZone == "" || !validBounds(d.rangeBounds) ||
		len(d.members) > 256 || len(d.plans) > 128 || len(d.timeline) > 4096 {
		return "Invalid or unsupported Orchestration observation."
	}
	plans := map[string]bool{}
	for _, plan := range d.plans {
		id, _ := Str(Path(plan, "id"))
		if id == "" {
			return "A plan UUID is missing."
		}
		name, _ := Str(Path(plan, "name"))
		revision, revisionOK := U64(Path(plan, "revision"))
		_, fields := Path(plan, "fields").(*Object)
		_, schedule := Path(plan, "schedule").(*Object)
		_, targets := Arr(Path(plan, "targets"))
		_, members := Arr(Path(plan, "members"))
		_, enabled := Bool(Path(plan, "enabled"))
		_, priority := I64(Path(plan, "priority"))
		if plans[id] || name == "" || !revisionOK || revision == 0 || revision > orchSafeInteger || !fields || !schedule ||
			!targets || !members || !enabled || !priority {
			return "Invalid Orchestration plan observation."
		}
		plans[id] = true
	}
	ids := map[string]bool{}
	for _, member := range d.members {
		e := member.effective
		if member.identityID == "" || member.name == "" || ids[member.identityID] ||
			!slices.Contains([]string{"awake", "low", "focus", "sleep"}, e.state.value) ||
			!slices.Contains([]string{"anyone", "leads", "paused"}, e.sending.value) ||
			!slices.Contains([]string{"run", "hold"}, e.routine.value) ||
			e.talkLimit.value != nil && *e.talkLimit.value == 0 ||
			e.receiving.available != (e.receiving.value != nil) ||
			!e.receiving.available && e.receiving.proposed == nil ||
			member.nextChangeAtMS != nil && *member.nextChangeAtMS > orchSafeInteger {
			return "Invalid Orchestration member observation."
		}
		ids[member.identityID] = true
		for _, source := range e.sources() {
			if !slices.Contains([]string{"base", "plan", "member", "focus"}, source.kind) || source.revision > orchSafeInteger ||
				source.slot != nil && !validBounds(*source.slot) {
				return "Invalid Orchestration source observation."
			}
		}
		for _, receiving := range []*orchReceiving{e.receiving.value, e.receiving.proposed} {
			if receiving != nil && receiving.mode == receivingBatch && (receiving.intervalMS == 0 || receiving.intervalMS > orchSafeInteger) {
				return "Invalid Orchestration receiving interval."
			}
		}
	}
	for _, interval := range d.timeline {
		if interval.startMS >= interval.endMS || interval.endMS > orchSafeInteger {
			return "Invalid Orchestration timeline observation."
		}
	}
	return ""
}

func (d *orchOverview) planName(id string) string {
	for _, plan := range d.plans {
		if planID, _ := Str(Path(plan, "id")); planID == id {
			if name, ok := Str(Path(plan, "name")); ok {
				return name
			}
		}
	}
	return id
}

// sourceLabel names where a value comes from; revisions and identities
// stay in the CLI.
func (d *orchOverview) sourceLabel(source orchSource) string {
	switch source.kind {
	case "base":
		return "Base"
	case "focus":
		return "Personal focus"
	case "member":
		return "Member setting"
	}
	if source.planID != nil {
		return d.planName(*source.planID)
	}
	return source.kind
}

// orchVerdict is one ordered route's sending verdict (#4892).
type orchVerdict uint8

const (
	verdictAllowed orchVerdict = iota
	verdictBlocked
	verdictNeedsPerson
)

type orchRoute struct {
	verdict orchVerdict
	// grant is set for a person's grant, until that instant; otherwise the
	// route follows policy.
	grantUntilMS *uint64
	policy       orchSource
}

type orchPair struct{ from, to string }

func readOrchRoute(v any) (orchPair, orchRoute, bool) {
	var route orchRoute
	verdict, _ := Str(Path(v, "verdict"))
	switch verdict {
	case "allowed":
		route.verdict = verdictAllowed
	case "blocked":
		route.verdict = verdictBlocked
	case "needs_person":
		route.verdict = verdictNeedsPerson
	default:
		return orchPair{}, route, false
	}
	kind, ok := Str(Path(v, "source", "kind"))
	if !ok {
		return orchPair{}, route, false
	}
	if kind == "grant" {
		until, ok := U64(Path(v, "source", "grantUntilMs"))
		if !ok {
			return orchPair{}, route, false
		}
		route.grantUntilMS = &until
	} else if route.policy, ok = readOrchSource(Path(v, "source")); !ok {
		return orchPair{}, route, false
	}
	from, ok1 := Str(Path(v, "from"))
	to, ok2 := Str(Path(v, "to"))
	return orchPair{from, to}, route, ok1 && ok2
}

// orchTalkPair is one agent pair from Core's talks view.
type orchTalkPair struct {
	ids                     orchPair
	count                   uint64
	limit                   *uint64
	held                    bool
	lastAtMS, windowStartMS *uint64
}

func readOrchTalkPair(v any) (orchTalkPair, bool) {
	members, ok := Arr(Path(v, "members"))
	if !ok || len(members) != 2 {
		return orchTalkPair{}, false
	}
	_, n1 := Str(Path(members[0], "name"))
	_, n2 := Str(Path(members[1], "name"))
	a, ok1 := Str(Path(members[0], "identityId"))
	b, ok2 := Str(Path(members[1], "identityId"))
	count, ok3 := U64(Path(v, "count"))
	if !n1 || !n2 || !ok1 || !ok2 || !ok3 {
		return orchTalkPair{}, false
	}
	pair := orchTalkPair{ids: orchPair{a, b}, count: count}
	if limit := Path(v, "limit"); limit != nil {
		n, ok := U64(limit)
		if !ok {
			return pair, false
		}
		pair.limit = &n
	}
	switch state, _ := Str(Path(v, "state")); state {
	case "held":
		pair.held = true
	case "open":
	default:
		return pair, false
	}
	if n, ok := U64(Path(v, "lastAtMs")); ok {
		pair.lastAtMS = &n
	}
	if n, ok := U64(Path(v, "windowStartMs")); ok {
		pair.windowStartMS = &n
	}
	return pair, true
}

// orchSending is what Core's sending views said; a nil view is one an
// older Core does not have.
type orchSending struct {
	routes                    map[orchPair]orchRoute
	talks                     []orchTalkPair
	talksRead                 bool
	leads                     []string
	leadsRead                 bool
	talksTruncated, truncated bool
}

func (s orchSending) route(from, to string) *orchRoute {
	if route, ok := s.routes[orchPair{from, to}]; ok {
		return &route
	}
	return nil
}

func (s orchSending) pair(a, b string) *orchTalkPair {
	for i := range s.talks {
		p := s.talks[i].ids
		if p.from == a && p.to == b || p.from == b && p.to == a {
			return &s.talks[i]
		}
	}
	return nil
}

// orchPlanFields are the policy fields a plan may set, in board order.
var orchPlanFields = [][2]string{{"state", "state"}, {"sending", "sending"}, {"receiving", "receiving"}, {"routine", "routine"}, {"talkLimit", "talk limit"}}

// orchPlanRow is one plan as the board shows it.
type orchPlanRow struct {
	id, name        string
	enabled         bool
	priority        int64
	who, when, sets string
	// endsMS: when a one-off schedule ends; past it the plan is "ended".
	endsMS *uint64
}

func (p orchPlanRow) ended(atMS uint64) bool { return p.endsMS != nil && *p.endsMS <= atMS }

func orchPlural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func readOrchPlanRow(plan any, members []orchMember, zone *time.Location) orchPlanRow {
	former := 0
	var who []string
	targets, _ := Arr(Path(plan, "targets"))
	for _, target := range targets {
		switch kind, _ := Str(Path(target, "kind")); kind {
		case "all":
			who = append(who, "everyone")
		case "pattern":
			pattern, ok := Str(Path(target, "pattern"))
			if !ok {
				pattern = "?"
			}
			who = append(who, pattern)
		default:
			id, _ := Str(Path(target, "id"))
			at := slices.IndexFunc(members, func(m orchMember) bool { return m.identityID == id })
			if at < 0 {
				former++
			} else {
				who = append(who, members[at].name)
			}
		}
	}
	if former > 0 {
		who = append(who, "+"+orchPlural(former, "former member"))
	}
	fields := Path(plan, "fields")
	var sets []string
	for _, field := range orchPlanFields {
		if orchHasKey(fields, field[0]) {
			sets = append(sets, field[1]+" "+orchFieldValue(field[0], Path(fields, field[0])))
		}
	}
	if overrides, _ := Arr(Path(plan, "members")); len(overrides) > 0 {
		sets = append(sets, orchPlural(len(overrides), "member override"))
	}
	row := orchPlanRow{who: "no one", sets: "nothing", name: "?"}
	row.id, _ = Str(Path(plan, "id"))
	if name, ok := Str(Path(plan, "name")); ok {
		row.name = name
	}
	enabled, _ := Bool(Path(plan, "enabled"))
	row.enabled = enabled
	row.priority, _ = I64(Path(plan, "priority"))
	if len(who) > 0 {
		row.who = strings.Join(who, ", ")
	}
	if len(sets) > 0 {
		row.sets = strings.Join(sets, " · ")
	}
	schedule := Path(plan, "schedule")
	row.when = orchScheduleText(schedule, zone)
	if kind, _ := Str(Path(schedule, "kind")); kind == "once" {
		if end, ok := U64(Path(schedule, "endMs")); ok {
			row.endsMS = &end
		}
	}
	return row
}

// orchFieldValue is a plan field's value in words.
func orchFieldValue(key string, value any) string {
	switch key {
	case "talkLimit":
		if value == nil {
			return "unlimited"
		}
		return Encode(value) + "/h"
	case "receiving":
		if receiving, ok := readOrchReceiving(value); ok && receiving != nil {
			return receiving.label()
		}
		return "?"
	case "sending":
		word, ok := Str(value)
		switch {
		case !ok:
			return "?"
		case word == "leads":
			return "leads only"
		}
		return word
	case "state":
		word, ok := Str(value)
		if !ok {
			word = "?"
		}
		first, size := utf8.DecodeRuneInString(word)
		if size == 0 {
			return ""
		}
		return string(unicode.ToUpper(first)) + word[size:]
	}
	if word, ok := Str(value); ok {
		return word
	}
	return "?"
}

// orchScheduleText is a plan schedule in words.
func orchScheduleText(schedule any, zone *time.Location) string {
	hours := func() string {
		if allDay, _ := Bool(Path(schedule, "allDay")); allDay {
			return "all day"
		}
		start, ok := Str(Path(schedule, "start"))
		if !ok {
			start = "?"
		}
		end, ok := Str(Path(schedule, "end"))
		if !ok {
			end = "?"
		}
		return start + "–" + end
	}
	switch kind, _ := Str(Path(schedule, "kind")); kind {
	case "always":
		return "always"
	case "daily":
		return "every day " + hours()
	case "weekly":
		var days []uint64
		items, _ := Arr(Path(schedule, "weekdays"))
		for _, item := range items {
			if day, ok := U64(item); ok {
				days = append(days, day)
			}
		}
		var names string
		switch {
		case slices.Equal(days, []uint64{1, 2, 3, 4, 5}):
			names = "weekdays"
		case slices.Equal(days, []uint64{6, 7}):
			names = "weekends"
		case slices.Equal(days, []uint64{1, 2, 3, 4, 5, 6, 7}):
			names = "every day"
		default:
			var words []string
			for _, day := range days {
				words = append(words, map[uint64]string{1: "Mon", 2: "Tue", 3: "Wed", 4: "Thu", 5: "Fri", 6: "Sat"}[day])
				if day < 1 || day > 6 {
					words[len(words)-1] = "Sun"
				}
			}
			names = strings.Join(words, " ")
		}
		every := ""
		if n, ok := U64(Path(schedule, "intervalWeeks")); ok && n > 1 {
			every = fmt.Sprintf(" · every %d weeks", n)
		}
		return names + " " + hours() + every
	case "once":
		at := func(key string) string {
			ms, ok := U64(Path(schedule, key))
			if !ok {
				return "?"
			}
			return time.UnixMilli(int64(ms)).In(zone).Format("Jan 2 15:04")
		}
		return at("startMs") + " – " + at("endMs")
	}
	return "?"
}

// orchJobs is the jobs read, scoped to the Jobs section: a jobs problem
// never hides the rest of the tab.
type orchJobs struct {
	listed      *cronJobRows
	unavailable bool
	failed      string
}

type orchSnapshot struct {
	zone                *time.Location
	document            *orchOverview
	sending             orchSending
	times, short, clock map[uint64]string
	writes              bool
	jobs                orchJobs
	planRows            []orchPlanRow
	owner               *DigestOwnerDocument
	ownerErr            *string
	ownerRead           bool
	ownerTalk           []ownerSaid
}

func newOrchSnapshot(document *orchOverview, sending orchSending, writes bool, jobs orchJobs) (*orchSnapshot, string) {
	zone, err := time.LoadLocation(document.timeZone)
	if err != nil {
		return nil, "Orchestration calendar zone is unavailable."
	}
	instants := map[uint64]bool{document.atMS: true, document.observedAtMS: true, document.rangeBounds.startMS: true, document.rangeBounds.endMS: true}
	add := func(ms *uint64) {
		if ms != nil {
			instants[*ms] = true
		}
	}
	for _, interval := range document.timeline {
		instants[interval.startMS], instants[interval.endMS] = true, true
	}
	for _, pair := range sending.talks {
		add(pair.lastAtMS)
		add(pair.windowStartMS)
	}
	for _, route := range sending.routes {
		add(route.grantUntilMS)
	}
	for _, member := range document.members {
		add(member.nextChangeAtMS)
		for _, source := range member.effective.sources() {
			if source.slot != nil {
				instants[source.slot.startMS], instants[source.slot.endMS] = true, true
			}
		}
	}
	if jobs.listed != nil {
		for _, job := range jobs.listed.rows {
			add(job.nextMS())
			for _, run := range job.recentRuns {
				instants[run.atMS] = true
			}
			if job.failure != nil {
				instants[job.failure.slotMS] = true
			}
		}
		rank := func(job cronJobRow) int {
			switch job.state {
			case cronJobPaused:
				return 1
			case cronJobNoOwner:
				return 2
			}
			return 0
		}
		sort.SliceStable(jobs.listed.rows, func(i, j int) bool {
			a, b := jobs.listed.rows[i], jobs.listed.rows[j]
			if rank(a) != rank(b) {
				return rank(a) < rank(b)
			}
			an, bn := a.nextMS(), b.nextMS()
			if (an == nil) != (bn == nil) {
				return an != nil
			}
			return an != nil && *an < *bn
		})
	}
	zoned := func(ms uint64) time.Time { return time.UnixMilli(int64(ms)).In(zone) }
	day := zoned(document.atMS)
	snapshot := &orchSnapshot{zone: zone, document: document, sending: sending, writes: writes, jobs: jobs,
		times: map[uint64]string{}, short: map[uint64]string{}, clock: map[uint64]string{}}
	for ms := range instants {
		at := zoned(ms)
		snapshot.times[ms] = at.Format("2006-01-02 15:04 -07:00")
		snapshot.short[ms] = at.Format("Mon 15:04")
		if at.Year() == day.Year() && at.YearDay() == day.YearDay() {
			snapshot.clock[ms] = at.Format("15:04")
		} else {
			snapshot.clock[ms] = at.Format("Mon 15:04")
		}
	}
	for _, plan := range document.plans {
		snapshot.planRows = append(snapshot.planRows, readOrchPlanRow(plan, document.members, zone))
	}
	return snapshot, ""
}

func (s *orchSnapshot) shortTime(ms uint64) string {
	if text, ok := s.short[ms]; ok {
		return text
	}
	return s.time(ms)
}

func (s *orchSnapshot) clockTime(ms uint64) string {
	if text, ok := s.clock[ms]; ok {
		return text
	}
	return s.shortTime(ms)
}

func (s *orchSnapshot) time(ms uint64) string {
	if text, ok := s.times[ms]; ok {
		return text
	}
	return fmt.Sprintf("%d ms", ms)
}

// plansInPriorityOrder: highest priority first, then name, then id.
func (s *orchSnapshot) plansInPriorityOrder() []int {
	order := make([]int, len(s.planRows))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := s.planRows[order[i]], s.planRows[order[j]]
		if a.priority != b.priority {
			return a.priority > b.priority
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.id < b.id
	})
	return order
}
