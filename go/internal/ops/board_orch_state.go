package ops

import (
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// Orchestration holds public observations and local view state; Core owns
// every policy (orchestration/mod.rs).

// orchSection is an Activity area that takes focus, in Tab order. The
// context panel is never focused.
type orchSection uint8

const (
	// sectionChart is the usage chart band.
	sectionChart orchSection = iota
	// sectionAgents is agents by TOK.
	sectionAgents
	// sectionMatrix is who can talk to whom.
	sectionMatrix
	// sectionDeck is the bottom deck: Rules, Jobs or the Digest owner.
	sectionDeck
)

var orchSectionOrder = []orchSection{sectionAgents, sectionMatrix, sectionDeck, sectionChart}

// orchRuleRow is one Rules page row: a plan by its index, or the folded
// row for this many ended one-off rules.
type orchRuleRow struct {
	plan  int
	ended int
	// isEnded: the row is the folded ended row.
	isEnded bool
}

type orchDeckPage uint8

const (
	deckRules orchDeckPage = iota
	deckJobs
	deckOwner
)

var orchDeckOrder = []orchDeckPage{deckRules, deckJobs, deckOwner}

func (p orchDeckPage) title() string { return [...]string{"Rules", "Jobs", "Owner"}[p] }

type orchHeader uint8

const (
	matrixHeaderNone orchHeader = iota
	matrixHeaderSender
	matrixHeaderRecipient
)

// orchMatrixScope is a squad room, or the leads (room "").
type orchMatrixScope struct {
	room  string
	leads bool
	all   bool
}

type orchMatrixSelection struct {
	header orchHeader
	narrow bool
	heat   bool
	scope  *orchMatrixScope
}

type orchControlKind uint8

const (
	controlSelectSection orchControlKind = iota
	controlDigestWindow
	controlMatrixCell
	controlPlan
	controlEndedRow
	controlJob
	controlOwnerChoose
	controlOwnerCard
	controlOwnerApply
	controlOwnerDismiss
	controlDispatch
	controlInspectRoute
	controlPreviewTime
	controlRecipient
)

// orchControl is what a press on a painted orchestration area does.
type orchControl struct {
	kind     orchControlKind
	command  string
	instant  uint64
	section  orchSection
	row, col int
	header   orchHeader
	// index is a plan's (controlPlan) or a job's (controlJob).
	index int
}

type orchHit struct {
	area    tui.Rect
	control orchControl
}

// orchEdge is a step that reads the neighbouring range: its direction, the
// instant it started from and what to restore when that range holds no
// further change.
type orchEdge struct {
	later     bool
	fromMS    uint64
	followNow bool
	prior     *orchReport
}

type orchReport struct {
	query    orchQuery
	snapshot *orchSnapshot
}

type orchState struct {
	painted      dispatchSelection
	showUsage    bool
	trialMinutes int
	routeBack    *trialOrigin
	order        impactOrder
	impactPeriod *DigestWindow
	query        orchQuery
	section      orchSection
	// job is the selected job, by Core's job UUID.
	job                *string
	followNow          bool
	selected, target   *string
	matrix             orchMatrixSelection
	planSelection      *string
	cursor             *uint64
	hits               []orchHit
	enlarge            bool
	report             *orchReport
	failure            *string
	unavailable        bool
	note               *string
	edge               *orchEdge
	deck               orchDeckPage
	onEnded, endedOpen bool
	ownerCard          int
	// ownerPending is the card whose change is in preview or apply.
	ownerPending *ownerPending
	// form is the rule editor; a hidden one keeps its draft.
	form *orchPlanForm
	// why is the open Why dialog.
	why     *orchWhy
	jobText *activityJobText
	// requested is the read last asked for on the read lane.
	requested *orchRead
}

func newOrchState(nowMS uint64) orchState {
	return orchState{query: newOrchQuery(nowMS), section: sectionAgents, followNow: true}
}

func (q orchQuery) equal(o orchQuery) bool {
	return q.days == o.days && q.atMS == o.atMS && q.member == o.member && (q.plan == nil) == (o.plan == nil) && (q.plan == nil || *q.plan == *o.plan)
}

func (s *orchState) read() orchRead {
	return orchRead{query: s.query, cursor: s.cursor, followNow: s.followNow}
}

func (s *orchState) snapshot() *orchSnapshot {
	if s.report == nil || !s.report.query.equal(s.query) {
		return nil
	}
	return s.report.snapshot
}

func (s *orchState) invalidate() { s.hits = nil }

func (s *orchState) addHit(area tui.Rect, control orchControl) {
	s.hits = append(s.hits, orchHit{area, control})
}

// deckPages are the pages Core can fill: Jobs only when it lists jobs.
func (s *orchState) deckPages() []orchDeckPage {
	snapshot := s.snapshot()
	// Keep Jobs in place while a time preview is loading. Do not use
	// the prior observation to paint or authorize any job.
	if snapshot == nil && s.report != nil {
		snapshot = s.report.snapshot
	}
	return slices.DeleteFunc(slices.Clone(orchDeckOrder), func(page orchDeckPage) bool {
		return page == deckJobs && (snapshot == nil || snapshot.jobs.unavailable)
	})
}

func (s *orchState) onPage(page orchDeckPage) bool { return s.section == sectionDeck && s.deck == page }

// ruleRows are live rules by priority, the "N ended" row, and the ended
// rules while that row is open.
func (s *orchState) ruleRows() []orchRuleRow {
	snapshot := s.snapshot()
	if snapshot == nil {
		return nil
	}
	var live, ended []int
	for _, index := range snapshot.plansInPriorityOrder() {
		if snapshot.planRows[index].ended(snapshot.document.atMS) {
			ended = append(ended, index)
		} else {
			live = append(live, index)
		}
	}
	var rows []orchRuleRow
	for _, index := range live {
		rows = append(rows, orchRuleRow{plan: index})
	}
	if len(ended) > 0 {
		rows = append(rows, orchRuleRow{ended: len(ended), isEnded: true})
		if s.endedOpen {
			for _, index := range ended {
				rows = append(rows, orchRuleRow{plan: index})
			}
		}
	}
	return rows
}

// selectedRuleRow is the selected Rules row.
func (s *orchState) selectedRuleRow() *orchRuleRow {
	rows := s.ruleRows()
	snapshot := s.snapshot()
	for i := range rows {
		switch {
		case s.onEnded && rows[i].isEnded:
			return &rows[i]
		case !s.onEnded && !rows[i].isEnded && snapshot != nil && s.planSelection != nil && rows[i].plan < len(snapshot.planRows) &&
			snapshot.planRows[rows[i].plan].id == *s.planSelection:
			return &rows[i]
		}
	}
	return nil
}

func (s *orchState) selectedPlan() *orchPlanRow {
	snapshot := s.snapshot()
	if s.onEnded || s.planSelection == nil || snapshot == nil {
		return nil
	}
	for i := range snapshot.planRows {
		if snapshot.planRows[i].id == *s.planSelection {
			return &snapshot.planRows[i]
		}
	}
	return nil
}

func (s *orchState) selectedJob() *cronJobRow {
	snapshot := s.snapshot()
	if s.job == nil || snapshot == nil || snapshot.jobs.listed == nil {
		return nil
	}
	for i := range snapshot.jobs.listed.rows {
		if snapshot.jobs.listed.rows[i].jobID == *s.job {
			return &snapshot.jobs.listed.rows[i]
		}
	}
	return nil
}

func hasMember(snapshot *orchSnapshot, id *string) bool {
	return id != nil && slices.ContainsFunc(snapshot.document.members, func(m orchMember) bool { return m.identityID == *id })
}

func (s *orchState) apply(read orchRead, observation orchObservation) {
	current := s.read()
	if !read.query.equal(current.query) || read.followNow != current.followNow || !sameCursor(read.cursor, current.cursor) {
		return
	}
	switch observation.kind {
	case orchReady:
		snapshot := observation.snapshot
		members := snapshot.document.members
		if !hasMember(snapshot, s.selected) {
			s.selected = nil
			if len(members) > 0 {
				s.selected = &members[0].identityID
			}
		}
		if !hasMember(snapshot, s.target) {
			s.target = nil
			for i := range members {
				if s.selected == nil || members[i].identityID != *s.selected {
					s.target = &members[i].identityID
					break
				}
			}
		}
		if s.planSelection == nil || !slices.ContainsFunc(snapshot.document.plans, func(plan any) bool {
			id, _ := Str(Path(plan, "id"))
			return id == *s.planSelection
		}) {
			s.planSelection = nil
			if len(snapshot.document.plans) > 0 {
				s.planSelection = orchOptText(Path(snapshot.document.plans[0], "id"))
			}
		}
		var jobs []cronJobRow
		if snapshot.jobs.listed != nil {
			jobs = snapshot.jobs.listed.rows
		}
		if s.job == nil || !slices.ContainsFunc(jobs, func(job cronJobRow) bool { return job.jobID == *s.job }) {
			s.job = nil
			if len(jobs) > 0 {
				s.job = &jobs[0].jobID
			}
		}
		s.report = &orchReport{read.query, snapshot}
		s.failure, s.unavailable = nil, false
		if edge := s.edge; edge != nil {
			s.edge = nil
			s.finishEdge(*edge)
		}
	case orchUnavailable:
		s.unavailable, s.failure, s.report = true, nil, nil
	case orchFailed:
		failure := observation.failure
		s.failure = &failure
	}
}

func sameCursor(a, b *uint64) bool { return (a == nil) == (b == nil) && (a == nil || *a == *b) }

// boundaries are every instant where the effective policy may change.
func orchBoundaries(snapshot *orchSnapshot) []uint64 {
	var at []uint64
	for _, interval := range snapshot.document.timeline {
		at = append(at, interval.startMS, interval.endMS)
	}
	for _, member := range snapshot.document.members {
		if member.nextChangeAtMS != nil {
			at = append(at, *member.nextChangeAtMS)
		}
	}
	slices.Sort(at)
	return slices.Compact(at)
}

func orchBeyond(boundaries []uint64, from uint64, later bool) *uint64 {
	if later {
		for _, at := range boundaries {
			if at > from {
				return &at
			}
		}
		return nil
	}
	for i := len(boundaries) - 1; i >= 0; i-- {
		if boundaries[i] < from {
			return &boundaries[i]
		}
	}
	return nil
}

// step is [ or ]: the previous or next change in the held range; past its
// ends, one read of the neighbouring range.
func (s *orchState) step(later bool) bool {
	snapshot := s.snapshot()
	if snapshot == nil {
		return false
	}
	from := s.query.atMS
	next := orchBeyond(orchBoundaries(snapshot), from, later)
	target := snapshot.document.rangeBounds.endMS
	if !later {
		target = max(snapshot.document.rangeBounds.startMS, 1) - 1
	}
	s.note = nil
	s.matrix.heat = false
	if next != nil {
		s.query.atMS, s.followNow = *next, false
		return true
	}
	if target == from {
		return false
	}
	s.edge = &orchEdge{later: later, fromMS: from, followNow: s.followNow, prior: s.report}
	s.query.atMS, s.followNow = target, false
	return true
}

func (s *orchState) finishEdge(edge orchEdge) {
	var found *uint64
	if snapshot := s.snapshot(); snapshot != nil {
		found = orchBeyond(orchBoundaries(snapshot), edge.fromMS, edge.later)
	}
	switch {
	case found != nil:
		s.query.atMS = *found
	case edge.prior != nil:
		s.followNow = edge.followNow
		s.query = edge.prior.query
		s.report = edge.prior
		note := "no earlier change"
		if edge.later {
			note = "no later change"
		}
		s.note = &note
	}
}

// now is back to now, dropping any pending edge step.
func (s *orchState) now(nowMS uint64) {
	s.edge, s.note = nil, nil
	s.followNow, s.query.atMS = true, nowMS
}

func (s *orchState) rangeDays(days uint8) {
	s.edge = nil
	s.query.days = days
}

// tick follows now past the next boundary.
func (s *orchState) tick(nowMS uint64) bool {
	snapshot := s.snapshot()
	if !s.followNow || snapshot == nil {
		return false
	}
	var boundary *uint64
	for _, at := range orchBoundaries(snapshot) {
		if at > s.query.atMS {
			boundary = &at
			break
		}
	}
	if boundary != nil && nowMS >= *boundary {
		s.query.atMS = nowMS
		return true
	}
	return false
}
