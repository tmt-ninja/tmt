package pagecheck

import "strconv"

const (
	questionTag = "tmt-question"
	groupTag    = "tmt-questions"
	readTag     = "tmt-read"
	reviewTag   = "tmt-review"
)

type survey struct {
	holders, split map[string]int
	open           map[*element]bool
	failed         map[*element]string
	titles         map[*element]string
}

func (s survey) holds(n *element) bool { return n.closest(groupTag) == nil || s.open[n.parent] }

func (s survey) silencing(n *element) *element {
	for a := n.parent; a != nil; a = a.parent {
		if s.failed[a] != "" {
			return a
		}
	}
	return nil
}

func groupTitle(n *element) (string, string) {
	if !ValidQuestionID(n.id()) {
		return "", "group-id-invalid"
	}
	if n.closest(groupTag, questionTag, readTag) != nil {
		return "", "group-nested"
	}
	var titles, count int
	var title string
	for _, child := range n.children {
		if child.name == questionTag {
			count++
		}
		if child.name == "p" && child.has("data-title") {
			titles++
			title = collapse(child.text(""))
		}
	}
	switch {
	case titles == 0:
		return "", "group-title-missing"
	case titles > 1:
		return "", "group-title-multiple"
	case title == "":
		return "", "group-title-empty"
	case over(title, maxTitle):
		return "", "group-title-too-long"
	case control(title):
		return "", "group-title-control"
	case count > maxGroup:
		return "", "group-questions-too-many"
	}
	return title, ""
}

// A malformed group silences its descendants. Only structurally open groups
// contribute direct question IDs before duplicate resolution.
func (r *Report) survey(groups, questions, reviews, readings []*element) survey {
	s := survey{map[string]int{}, map[string]int{}, map[*element]bool{}, map[*element]string{}, map[*element]string{}}
	for _, n := range questions {
		if id := n.attr("data-group"); ValidQuestionID(id) && n.closest(groupTag, questionTag, readTag) == nil {
			s.split[id]++
			s.holders[id] = 1
		}
	}
	structural := map[*element]string{}
	for _, g := range groups {
		s.holders[g.id()]++
		s.titles[g], structural[g] = groupTitle(g)
		s.open[g] = structural[g] == ""
	}
	for _, list := range [][]*element{reviews, readings, questions} {
		for _, n := range list {
			if n.name != questionTag || s.holds(n) {
				s.holders[n.id()]++
			}
		}
	}
	for _, g := range groups {
		if s.silencing(g) != nil {
			continue
		}
		code := structural[g]
		if ValidQuestionID(g.id()) && s.holders[g.id()] > 1 {
			code = "group-id-duplicate"
		}
		if code != "" {
			s.failed[g] = code
		}
	}
	skipped := map[*element]int{}
	for _, n := range questions {
		skipped[s.silencing(n)]++
	}
	for _, g := range groups {
		if code := s.failed[g]; code != "" {
			count := skipped[g]
			r.add(g, "ignored", code).QuestionsSkipped = &count
		}
	}
	return s
}

func (r *Report) label(n *element, index int) string {
	label := collapse(n.attr("data-label"))
	bad := false
	if over(label, maxLabel) {
		r.add(n, "warning", "group-label-too-long")
		bad = true
	}
	if control(label) {
		r.add(n, "warning", "group-label-control")
		bad = true
	}
	if n.has("data-form") {
		r.add(n, "warning", "question-form-member")
	}
	if bad || label == "" {
		return "Q" + strconv.Itoa(index)
	}
	return label
}

func (r *Report) addQuestion(n *element, q Question, s survey, shown map[string]int) {
	owner := n.closest(groupTag)
	id := q.ID
	if owner != nil {
		id = owner.id()
		q.Group = &id
	} else if q.Group != nil {
		id = *q.Group
	}
	index, exists := shown[id]
	if !exists {
		index = len(r.Groups)
		shown[id] = index
		g := Group{ID: id, Split: owner == nil && q.Group != nil}
		target, invalid := n, "question-form-invalid"
		if owner != nil {
			title := s.titles[owner]
			g.Title = &title
			target, invalid = owner, "group-form-invalid"
		}
		if !g.Split && target.has("data-form") {
			if target.attr("data-form") == "chip" {
				g.Form = "chip"
			} else {
				r.add(target, "warning", invalid)
			}
		}
		r.Groups = append(r.Groups, g)
	}
	g := &r.Groups[index]
	g.Questions = append(g.Questions, q.ID)
	if owner != nil {
		label := r.label(n, len(g.Questions))
		q.Label = &label
	}
	r.Questions = append(r.Questions, q)
}
