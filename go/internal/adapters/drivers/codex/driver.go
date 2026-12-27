package codex

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Driver prepares interactive Codex launches with an embedded runtime by default.
type Driver struct {
	Executable string
	// HookExecutable opts in after the caller has wired the Codex callbacks.
	HookExecutable string
}

var _ ports.Driver = Driver{}

func (Driver) Name() string { return "codex" }

func (d Driver) LaunchCommand(launch ports.AgentLaunch) (ports.ProcessSpec, error) {
	return d.launchCommand(launch, true)
}

// ChannelLaunchCommand prepares the same invocation settings for enrollment.
// The owned endpoint selects remote mode later, after it proves its identity.
func (d Driver) ChannelLaunchCommand(launch ports.AgentLaunch) (ports.ProcessSpec, error) {
	return d.launchCommand(launch, false)
}

func (d Driver) launchCommand(launch ports.AgentLaunch, embedded bool) (ports.ProcessSpec, error) {
	var args []string
	if launch.Resume != "" {
		if !drivers.ExactSession(launch.Resume) {
			return ports.ProcessSpec{}, errors.New("Codex resume requires an exact thread UUID")
		}
		args = append(args, "resume")
	}
	if launch.Model != "" {
		args = append(args, "-m", launch.Model)
	}
	if launch.Effort != "" {
		// Encode the value as a quoted TOML basic string rather than inserting
		// caller text into the provider configuration expression.
		effort, err := output.Marshal(launch.Effort)
		if err != nil {
			return ports.ProcessSpec{}, err
		}
		args = append(args, "-c", "model_reasoning_effort="+string(effort))
	}
	if launch.Resume != "" {
		args = append(args, launch.Resume)
	}
	// Exact resume keeps --no-daemon after the session. Fresh launches add it during preparation.
	if embedded && launch.Resume != "" && embeddedByDefault(launch.Extra) {
		args = append(args, "--no-daemon")
	}
	// Codex discovers skills in its own roots. Approved setup owns publication.
	command, err := drivers.Command(d.Name(), d.Executable, launch, append(args, launch.Extra...))
	if err == nil && d.HookExecutable != "" {
		// An unsupported provider config layer leaves the original launch intact.
		if composed, hookErr := AddLaunchHooks(command, d.HookExecutable); hookErr == nil {
			command = composed
		}
	}
	return command, err
}

func embeddedByDefault(extra []string) bool {
	for i := 0; i < len(extra); i++ {
		arg := extra[i]
		if arg == "resume" || arg == "fork" {
			continue
		}
		if arg == "--" {
			break
		}
		flag, _, inline := splitLaunchOption(arg)
		switch {
		case flag == "--remote" || flag == "--no-daemon" || codexSubcommand(arg):
			return false
		case launchOptionTakesValue(flag):
			if !inline {
				i++
			}
		case !strings.HasPrefix(arg, "-"):
			return true // First positional prompt; further words are not options.
		}
	}
	return true
}

var screenRules = drivers.ScreenRules{
	Prompts:   []string{"›", "› Ask Codex to do anything"},
	Busy:      regexp.MustCompile(`(?i)(?:^|[ (·•])esc to interrupt(?:\)|$| ⚠ )`),
	Questions: []string{"do you trust the contents of this directory?", "would you like to run the following command?"},
	Footer: func(line string) bool {
		return shortcutsRow(line) || (strings.Count(line, " · ") >= 2 && strings.Contains(line, " · Context "))
	},
	Unwrap: unwrapStatus,
}

// shortcutsRow is the last row below an empty input line of an idle Codex. A
// draft removes its left side and a running turn puts its interrupt hint there.
// Codex appends its warnings to it.
func shortcutsRow(line string) bool {
	line, _, _ = strings.Cut(line, " ⚠ ")
	return line == "? for shortcuts" || line == "← for agents · ? for shortcuts"
}

var statusContext = regexp.MustCompile(` · Context [0-9]+% `)

// unwrapStatus joins the status row that a narrow window broke over two to four
// lines. All that stands between the rule below the input line and the shortcuts
// row must be that one row: the rule gives the window's width, and Codex breaks
// a line only where the next word no longer fits. Any other text stays as it is.
func unwrapStatus(lines []string) []string {
	last := len(lines) - 1
	rule := last - 1
	for rule >= 0 && (strings.TrimSpace(lines[rule]) == "" || strings.Trim(strings.TrimSpace(lines[rule]), "─") != "") {
		rule--
	}
	status := lines[max(rule, 0)+1 : max(last, 1)]
	if rule < 1 || len(status) < 2 || len(status) > 4 || !shortcutsRow(strings.Join(strings.Fields(lines[last]), " ")) {
		return lines
	}
	width := utf8.RuneCountInString(strings.TrimSpace(lines[rule]))
	for i, line := range status {
		words := strings.Fields(line)
		if len(words) == 0 || i > 0 && uniseg.StringWidth(strings.TrimRight(status[i-1], " "))+1+uniseg.StringWidth(words[0]) < width {
			return lines
		}
	}
	joined := strings.Join(strings.Fields(strings.Join(status, " ")), " ")
	if !statusContext.MatchString(joined) {
		return lines
	}
	return append(slices.Clone(lines[:rule+1]), joined, lines[last])
}

func (Driver) Classify(screen ports.Screen) ports.DriverState {
	return drivers.ScreenState(screen, screenRules)
}

func (Driver) SubmitPlan(string) []ports.KeyStep { return drivers.Enter() }
