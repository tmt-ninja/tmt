package pagecheck

func (r *Report) reading(n *element, s survey) {
	v := verdict{report: r, node: n, prefix: "reading"}
	nested := n.closest(readTag, reviewTag, questionTag, groupTag) != nil || n.containsBlock()
	title := v.header(s, nested, "data-title")
	agent, why := n.attr("data-agent"), n.attr("data-why")
	v.reject(collapse(agent) == "" || over(agent, maxAgent) || control(agent), "agent-invalid")
	v.reject(collapse(why) == "" || over(why, maxTitle) || control(why), "why-invalid")
	if !v.failed {
		r.Readings = append(r.Readings, Reading{n.id(), title, agent, why})
	}
}

func (n *element) containsBlock() bool {
	for _, child := range n.children {
		switch child.name {
		case readTag, reviewTag, questionTag, groupTag:
			return true
		}
		if child.containsBlock() {
			return true
		}
	}
	return false
}
