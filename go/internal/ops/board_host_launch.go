package ops

import (
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// The board's view of `tmt host templates` (board/host_launch.rs): published
// hosts, the host Ops runs in, the operator's launch overrides and each
// driver's models and efforts, read on the action lane.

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
	status                        hostStatuses
	caller                        callerHost
	config                        *Config
	executable, displayExecutable string
	choices                       map[string]launchChoices
}

// Show a session picker only when the effective template uses the label.
func (l *launchLoaded) hasSession(host string) bool {
	if l == nil || host != tmuxHost && !externalSession(host) {
		return false
	}
	for _, h := range l.hosts {
		if h.Name != host {
			continue
		}
		argv := h.Argv
		if l.config != nil {
			if override, err := l.config.LaunchOverride(host); err == nil && override != nil {
				argv = override
			}
		}
		return contains(argv, "{session}")
	}
	return false
}

func (l *launchLoaded) label(name string) string {
	// A late status report must not rename the board's familiar choices.
	if l != nil && name != tmuxHost && name != builtInHost && name != "herdr" {
		if row := l.status.find(name); row != nil {
			return row.title
		}
	}
	return hostLabel(name)
}

// readLaunch is host_launch.rs read.
func readLaunch(core *Core) (*launchLoaded, *SquadError) {
	templates, err := core.JSON("host", "templates")
	if err != nil {
		return nil, err
	}
	hosts, refusal := LaunchHosts(templates)
	if refusal != "" {
		return nil, launchUnavailable(refusal)
	}
	executable := core.Executable()
	if strings.IndexFunc(executable, unicode.IsControl) >= 0 {
		return nil, launchUnavailable("Core executable cannot be copied.")
	}
	config, err := LoadConfig(core)
	if err != nil {
		return nil, err
	}
	search, _ := invoke.LookupEnv("PATH")
	return &launchLoaded{hosts: hosts, caller: callerHostOf(templates), config: config, choices: readLaunchChoices(core),
		executable: executable, displayExecutable: DisplayExecutable(executable, search)}, nil
}

// readLaunchChoices is `drivers.models`: suggestions only, so a failed read leaves none.
func readLaunchChoices(core *Core) map[string]launchChoices {
	words := func(value any) []string {
		var kept []string
		items, _ := Arr(value)
		for _, item := range items {
			if word, ok := item.(string); ok && word != "" && strings.IndexFunc(word, unicode.IsControl) < 0 {
				kept = append(kept, word)
			}
		}
		return kept
	}
	choices := map[string]launchChoices{}
	document, err := core.API("drivers.models", Obj())
	if err != nil {
		return choices
	}
	rows, _ := Arr(Path(document, "drivers"))
	for _, row := range rows {
		if driver, ok := Path(row, "driver").(string); ok {
			choices[driver] = launchChoices{models: words(Path(row, "models")), efforts: words(Path(row, "efforts"))}
		}
	}
	return choices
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
	if reason := l.status.refusal(host); reason != "" {
		return nil, launchUnavailable(reason)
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
	filled, problem := FillLaunch(host, argv, session, line)
	if problem != "" {
		return nil, launchUnavailable(problem)
	}
	return filled, nil
}
