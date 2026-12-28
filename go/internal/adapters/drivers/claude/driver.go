package claude

import (
	"errors"
	"regexp"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Driver prepares interactive Claude Code launches.
type Driver struct {
	Executable string // explicit CLI path, or search PATH when empty
}

var _ ports.Driver = Driver{}

func (Driver) Name() string { return "claude" }

func (d Driver) LaunchCommand(launch ports.AgentLaunch) (ports.ProcessSpec, error) {
	var args []string
	if launch.Resume != "" {
		if !drivers.ExactSession(launch.Resume) {
			return ports.ProcessSpec{}, errors.New("Claude resume requires an exact session UUID")
		}
		args = append(args, "--resume", launch.Resume)
	}
	if launch.Model != "" {
		args = append(args, "--model", launch.Model)
	}
	if launch.Effort != "" {
		args = append(args, "--effort", launch.Effort)
	}
	args = append(args, launch.Extra...)
	return drivers.Command(d.Name(), d.Executable, launch, args)
}

const (
	trustYes = `yes, i trust this folder`
	trustNo  = `no, exit`
)

var screenRules = drivers.ScreenRules{
	Prompts:   []string{"❯"},
	Busy:      regexp.MustCompile(`(?i)(?:^|[ (·•])esc to interrupt(?:[,·•].*)?\)?$`),
	Questions: []string{"do you want to proceed?", "would you like to proceed?", "do you want to make this edit", "do you trust the files in this folder?"},
	// Both choices must end the screen. A selection identifies the menu
	// even when the heading is out of view.
	QuestionAtEnd: regexp.MustCompile(`(?i)(?:^|\n)(?:` +
		`❯ ` + trustYes + `\n` + trustNo + `|` +
		trustYes + `\n❯ ` + trustNo + `|` +
		`trust this folder\?\n(?:.*\n)*` + trustYes + `\n` + trustNo +
		`)(?:\n+enter to confirm · esc to cancel)?$`),
	Footer: func(line string) bool {
		return line == "? for shortcuts" || strings.HasPrefix(line, "⏵⏵ ")
	},
}

func (Driver) Classify(screen ports.Screen) ports.DriverState {
	return drivers.ScreenState(screen, screenRules)
}

func (Driver) SubmitPlan(string) []ports.KeyStep { return drivers.Enter() }
