package ops

// Squad attention (attention.rs): how many rows wait on you or are blocked.

func waitsOnYou(row any) bool {
	if _, ok := Path(row, "pending").(string); ok {
		return true
	}
	requests, _ := Arr(Path(row, "waitingOnYou"))
	return len(requests) > 0
}

// Attention counts distinct rows waiting on you and blocked.
type Attention struct{ Waiting, Blocked int }

// State is waiting, blocked or normal.
func (a Attention) State() string {
	switch {
	case a.Waiting > 0:
		return "waiting"
	case a.Blocked > 0:
		return "blocked"
	}
	return "normal"
}

// Document is the public attention object.
func (a Attention) Document() *Object {
	return Obj("state", a.State(), "waiting", Num(int64(a.Waiting)), "blocked", Num(int64(a.Blocked)))
}

// AttentionDocument is a squad document's attention object.
func AttentionDocument(document *Object) *Object { return attentionOf(document).Document() }

func attentionOf(document *Object) Attention {
	waiting, blocked := map[string]bool{}, map[string]bool{}
	visit := func(row any) {
		id, ok := Str(Path(row, "id"))
		if !ok {
			if id, ok = Str(Path(row, "name")); !ok {
				return
			}
		}
		if waitsOnYou(row) {
			waiting[id] = true
		}
		if state, _ := Str(Path(row, "state")); state == "blocked" && Path(row, "state") != nil {
			blocked[id] = true
		}
	}
	if lead, ok := Path(document, "squad", "lead").(*Object); ok {
		visit(lead)
	}
	sections, _ := Arr(document.Get("sections"))
	for _, section := range sections {
		rows, _ := Arr(Path(section, "rows"))
		for _, row := range rows {
			visit(row)
		}
	}
	return Attention{len(waiting), len(blocked)}
}
