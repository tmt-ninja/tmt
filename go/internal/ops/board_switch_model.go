package ops

import "strings"

// A frozen public source and a requested relaunch, without provider or
// session ownership (board/switch_tool/model.rs).

// switchSource is the selected member as the operator reviewed it.
type switchSource struct {
	target      OpsTarget
	name        string
	observation *Object
}

// runtimeObservation is the part of a public row a relaunch depends on.
func runtimeObservation(row any) *Object {
	return Obj("pane", Path(row, "pane"), "location", Path(row, "location"), "runningDriver", Path(row, "runningDriver"),
		"driverSupport", Path(row, "driverSupport"), "unbound", Path(row, "session", "unbound"),
		"driver", Path(row, "resume", "driver"), "model", Path(row, "resume", "model"), "session", Path(row, "resume", "session"),
		"staleAtMs", Path(row, "resume", "staleAtMs"))
}

func frozenSource(target OpsTarget, name string, row any) switchSource {
	return switchSource{target: target, name: name, observation: runtimeObservation(row)}
}

func (s switchSource) id() string { return s.target.Identity }
func (s switchSource) host() string {
	text, _ := Str(Path(s.observation, "location", "host"))
	return text
}
func (s switchSource) session() string {
	text, _ := Str(Path(s.observation, "location", "session"))
	return text
}

func (s switchSource) driver() string {
	if text, ok := Str(s.observation.Get("runningDriver")); ok {
		return text
	}
	if text, ok := Str(s.observation.Get("driver")); ok {
		return text
	}
	return "unknown"
}

func (s switchSource) sameRuntimeObservation(row any) bool {
	return Encode(runtimeObservation(row)) == Encode(s.observation)
}

// switchReview is the confirmed `tmt resume --driver` a switch runs.
type switchReview struct {
	source                       switchSource
	driver, model                string
	effort                       *string
	command, outer               []string
	displayCommand, displayOuter []string
}

func newSwitchReview(source switchSource, driver, model string, loaded *launchLoaded) (*switchReview, string) {
	if driver == source.driver() {
		return nil, "Choose a different AI tool."
	}
	return prepareSwitch(source, driver, model, nil, loaded)
}

func switchReviewForEdit(source switchSource, driver, model string, effort *string, loaded *launchLoaded) (*switchReview, string) {
	if pane, _ := Str(source.observation.Get("pane")); driver == source.driver() && pane == "" {
		return nil, "The current container identity is unavailable; reopen before editing same-tool settings."
	}
	return prepareSwitch(source, driver, model, effort, loaded)
}

func prepareSwitch(source switchSource, driver, model string, effort *string, loaded *launchLoaded) (*switchReview, string) {
	if driver == "" || strings.HasPrefix(driver, "-") || strings.IndexFunc(driver, isControl) >= 0 {
		return nil, "Choose an AI tool executable."
	}
	if strings.IndexFunc(model, isControl) >= 0 {
		return nil, "Model cannot contain control characters."
	}
	if source.host() == "" || source.session() == "" {
		return nil, "Host session unavailable. Reopen after a public member observation."
	}
	command := []string{loaded.executable, "resume", "--driver=" + driver}
	if model != "" {
		command = append(command, "--model="+model)
	}
	if effort != nil {
		if *effort == "" || strings.IndexFunc(*effort, isControl) >= 0 {
			return nil, "Choose a valid effort."
		}
		command = append(command, "--effort="+*effort)
	}
	command = append(command, "--", source.id())
	outer, err := loaded.prepare(source.host(), source.session(), command)
	if err != nil {
		return nil, err.Message
	}
	display := append([]string(nil), command...)
	display[0] = loaded.displayExecutable
	displayOuter, err := loaded.prepare(source.host(), source.session(), display)
	if err != nil {
		return nil, err.Message
	}
	return &switchReview{source: source, driver: driver, model: model, effort: effort, command: command, outer: outer,
		displayCommand: display, displayOuter: displayOuter}, ""
}

func (r *switchReview) copy() string {
	if r.displayOuter != nil {
		return ShellLine(r.displayOuter)
	}
	return ShellLine(r.displayCommand)
}

func (r *switchReview) lines() []string {
	model := "Model: selected tool's remembered or default model"
	if r.model != "" {
		model = "Requested model: " + r.model
	}
	runs := "Run in a suitable host pane · copy only; nothing runs here"
	if r.outer != nil {
		runs = "Will run"
	}
	lines := []string{"Switch " + r.source.name + " from " + r.source.driver() + " to " + r.driver,
		"Destination: " + r.source.host() + " / " + r.source.session(), model, "",
		"1. Ask once for a handoff in notes; wait up to 30 seconds.",
		"2. Stop the old agent with one TERM; no force-kill.",
		"3. Start the new tool in a new window with the handoff.",
		"Name, UUID, notes and open requests stay.", "", runs, ShellLine(r.displayCommand)}
	if r.displayOuter != nil {
		lines = append(lines, "Opens with", ShellLine(r.displayOuter))
	}
	return lines
}
