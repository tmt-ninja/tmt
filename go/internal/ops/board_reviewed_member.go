package ops

// A member as the operator reviewed it: a later change of what it runs
// refuses the edit.

type reviewedMember struct{ observation *Object }

// runtimeObservation is the part of a public row a relaunch depends on.
func runtimeObservation(row any) *Object {
	return Obj("pane", Path(row, "pane"), "location", Path(row, "location"), "headless", Path(row, "headless"), "runningDriver", Path(row, "runningDriver"),
		"driverSupport", Path(row, "driverSupport"), "unbound", Path(row, "session", "unbound"),
		"driver", Path(row, "resume", "driver"), "model", Path(row, "resume", "model"), "session", Path(row, "resume", "session"),
		"staleAtMs", Path(row, "resume", "staleAtMs"))
}

func reviewed(row any) reviewedMember { return reviewedMember{runtimeObservation(row)} }

func (s reviewedMember) sameRuntimeObservation(row any) bool {
	return Encode(runtimeObservation(row)) == Encode(s.observation)
}
