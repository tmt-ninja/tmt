package pagecheck

func (r *Report) review(n *element, s survey, admitted []*element) {
	v := verdict{report: r, node: n, prefix: "review"}
	title := v.header(s, n.closest(reviewTag, questionTag, groupTag, readTag) != nil, "data-title")
	agent := n.attr("data-agent")
	v.reject(over(agent, maxAgent) || control(agent), "agent-invalid")
	if v.failed {
		return
	}
	section := Review{ID: n.id(), Title: title, Agent: agent, Questions: []string{}}
	for _, q := range admitted {
		for parent := q.parent; parent != nil; parent = parent.parent {
			if parent == n {
				section.Questions = append(section.Questions, q.id())
				break
			}
		}
	}
	r.Reviews = append(r.Reviews, section)
}
