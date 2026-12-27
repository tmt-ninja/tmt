package pagecheck

import "slices"

func description(n *element, marker, tag string, limit int) (*string, bool) {
	children := n.marked(marker)
	if len(children) == 0 {
		return nil, false
	}
	if len(children) != 1 || children[0].name != tag || !children[0].plain() {
		return nil, true
	}
	value := collapse(children[0].text(""))
	if value == "" || over(value, limit) || control(value) {
		return nil, true
	}
	return &value, false
}

type verdict struct {
	report *Report
	node   *element
	prefix string
	failed bool
}

func (v *verdict) reject(cond bool, rule string) {
	if cond {
		v.report.add(v.node, "ignored", v.prefix+"-"+rule)
		v.failed = true
	}
}

func (v *verdict) header(s survey, nested bool, marker string) string {
	n := v.node
	valid := ValidQuestionID(n.id())
	v.reject(!valid, "id-invalid")
	v.reject(valid && (n.name != questionTag || s.holds(n)) && s.holders[n.id()] > 1, "id-duplicate")
	v.reject(nested, "nested")
	headings := n.marked(marker)
	v.reject(len(headings) == 0, "heading-missing")
	v.reject(len(headings) > 1, "heading-multiple")
	if len(headings) != 1 {
		return ""
	}
	title := collapse(headings[0].text(""))
	v.reject(title == "", "title-empty")
	v.reject(over(title, maxTitle), "title-too-long")
	v.reject(control(title), "title-control")
	return title
}

func (r *Report) question(n *element, s survey) (Question, bool) {
	q := Question{ID: n.id(), Kind: n.attr("data-kind"), Agent: n.attr("data-agent"), Group: n.optional("data-group"), Choices: []Choice{}}
	v := verdict{report: r, node: n, prefix: "question"}
	q.Title = v.header(s, n.closest(questionTag, readTag) != nil, "data-question")
	container := n.closest(questionTag, groupTag)
	v.reject(container.is(groupTag) && container != n.parent, "group-child-invalid")
	if q.Group != nil {
		id := *q.Group
		v.reject(!ValidQuestionID(id), "group-id-invalid")
		v.reject(n.closest(groupTag, questionTag, readTag) != nil || ValidQuestionID(id) && s.holders[id] != 1, "group-conflict")
		v.reject(s.split[id] > maxGroup, "group-limit")
	}
	choiceKind := q.Kind == "single" || q.Kind == "multiple"
	textKind := q.Kind == "short" || q.Kind == "long"
	v.reject(!choiceKind && !textKind, "kind-invalid")
	labels := map[string]bool{}
	var duplicate, empty, long, invalid, badDescription bool
	for _, child := range n.marked("data-choice") {
		label := collapse(child.text("data-choice-description"))
		desc, bad := description(child, "data-choice-description", "span", maxChoiceDescription)
		q.Choices = append(q.Choices, Choice{label, desc})
		badDescription = badDescription || bad
		duplicate = duplicate || labels[label]
		labels[label] = true
		empty = empty || label == ""
		long = long || over(label, maxChoice)
		invalid = invalid || control(label)
	}
	v.reject(len(q.Choices) > maxChoices, "choices-too-many")
	v.reject(empty, "choice-empty")
	v.reject(long, "choice-too-long")
	v.reject(invalid, "choice-control")
	v.reject(duplicate, "choice-duplicate")
	v.reject(choiceKind && len(q.Choices) == 0, "choices-missing")
	v.reject(textKind && len(q.Choices) > 0, "choices-unexpected")
	v.reject(textKind && n.has("data-other"), "other-unexpected")
	v.reject(over(q.Agent, maxAgent) || control(q.Agent), "agent-invalid")
	if v.failed {
		return Question{}, false
	}
	q.Other = choiceKind
	if badDescription {
		r.add(n, "warning", "question-choice-description-invalid")
	}
	var bad bool
	q.Description, bad = description(n, "data-question-description", "p", maxDescription)
	if bad {
		r.add(n, "warning", "question-description-invalid")
	} else if q.Description == nil && !slices.Contains(r.Hints, "question-description-missing") {
		r.Hints = append(r.Hints, "question-description-missing")
	}
	return q, true
}

func (r *Report) questions(nodes []*element) {
	var questions, groups, reviews, readings []*element
	for _, n := range nodes {
		switch n.name {
		case questionTag:
			questions = append(questions, n)
			r.QuestionSources = append(r.QuestionSources, QuestionBlock{n.id(), n.attr("data-agent"), n.line, n.ordinal})
		case groupTag:
			groups = append(groups, n)
		case reviewTag:
			reviews = append(reviews, n)
		case readTag:
			readings = append(readings, n)
		}
	}
	r.QuestionBlocks, r.ReviewBlocks, r.ReadingBlocks = len(questions), len(reviews), len(readings)
	if len(questions) > maxQuestions {
		r.add(questions[maxQuestions], "ignored", "question-page-limit")
		return
	}
	if len(reviews) > maxReviews {
		r.add(reviews[maxReviews], "ignored", "review-page-limit")
		reviews = nil
	}
	if len(readings) > maxReadings {
		r.add(readings[maxReadings], "ignored", "reading-page-limit")
		readings = nil
	}
	s := r.survey(groups, questions, reviews, readings)
	shown := map[string]int{}
	var admitted []*element
	for _, n := range questions {
		if s.silencing(n) != nil {
			continue
		}
		if q, ok := r.question(n, s); ok {
			r.addQuestion(n, q, s, shown)
			admitted = append(admitted, n)
		}
	}
	for _, n := range groups {
		if _, ok := shown[n.id()]; !ok && s.failed[n] == "" && s.silencing(n) == nil {
			r.add(n, "ignored", "group-empty")
		}
	}
	for _, n := range reviews {
		r.review(n, s, admitted)
	}
	for _, n := range readings {
		r.reading(n, s)
	}
	for _, n := range nodes {
		if (n.has("data-question") || n.has("data-choice")) && !n.parent.is(questionTag) && s.silencing(n) == nil {
			r.add(n, "warning", "question-marker-misplaced")
		}
	}
}
