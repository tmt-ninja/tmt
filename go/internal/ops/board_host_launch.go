package ops

// The board's view of `tmt host templates` (board/host_launch.rs): published
// hosts, the host Ops runs in, the operator's launch overrides and each
// driver's models and efforts. The read joins with the input port's lane.

// callerHost is `callerHost`: advisory, never evidence.
type callerHost struct {
	known bool    // false: an older Core does not say, or several hosts match
	name  *string // nil with known: a plain terminal
}

func callerHostOf(document any) callerHost {
	object, ok := document.(*Object)
	if !ok || !object.Has("callerHost") {
		return callerHost{}
	}
	switch value := object.Get("callerHost").(type) {
	case nil:
		return callerHost{known: true}
	case string:
		return callerHost{known: true, name: &value}
	}
	return callerHost{}
}

type launchChoices struct{ models, efforts []string }

// launchLoaded is host_launch::Loaded.
type launchLoaded struct {
	hosts                         []LaunchHost
	caller                        callerHost
	config                        *Config
	executable, displayExecutable string
	choices                       map[string]launchChoices
}

func launchUnavailable(text string) *SquadError { return newError("SQUAD_LAUNCH_UNAVAILABLE", text) }

// prepare fills the host's launch template, or nil when the host prints its
// command for the operator to run.
func (l *launchLoaded) prepare(host, session string, command []string) ([]string, *SquadError) {
	var row *LaunchHost
	for index := range l.hosts {
		if h := &l.hosts[index]; h.Name == host && (h.State == "builtin" || h.State == "ok") {
			row = h
			break
		}
	}
	if row == nil {
		return nil, launchUnavailable("Choose an available published host.")
	}
	argv, err := l.config.LaunchOverride(host)
	if err != nil {
		return nil, err
	}
	if argv == nil {
		argv = row.Argv
	}
	line := ShellLine(command)
	if _, problem := FillLaunch([]string{"host", "{session}", "{command}"}, session, line); problem != "" {
		return nil, launchUnavailable(problem)
	}
	if argv == nil {
		return nil, nil
	}
	filled, problem := FillLaunch(argv, session, line)
	if problem != "" {
		return nil, launchUnavailable(problem)
	}
	return filled, nil
}
