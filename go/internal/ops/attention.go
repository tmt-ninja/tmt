package ops

// Squad attention (attention.rs): how many rows wait on you or are blocked.

func waitsOnYou(row any) bool {
	if _, ok := Path(row, "pending").(string); ok {
		return true
	}
	requests, _ := Arr(Path(row, "waitingOnYou"))
	return len(requests) > 0
}

// AttentionDocument counts distinct waiting and blocked rows of a squad document.
func AttentionDocument(document *Object) *Object {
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
	state := "normal"
	switch {
	case len(waiting) > 0:
		state = "waiting"
	case len(blocked) > 0:
		state = "blocked"
	}
	return Obj("state", state, "waiting", Num(int64(len(waiting))), "blocked", Num(int64(len(blocked))))
}
