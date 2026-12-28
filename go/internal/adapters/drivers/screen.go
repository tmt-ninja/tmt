package drivers

import (
	"regexp"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var screenSGR = regexp.MustCompile("\x1b\\[[0-9;:]*m")

// ScreenRules describes visible provider markers, separate from runtime and
// permission evidence. The footer is considered only below the composer.
type ScreenRules struct {
	Prompts   []string
	Busy      *regexp.Regexp
	Questions []string
	Footer    func(string) bool
	// QuestionAtEnd matches a menu at the end of the normalized screen.
	QuestionAtEnd *regexp.Regexp
	// Unwrap joins a row that a narrow window broke, on the plain lines of the
	// whole screen. It returns the lines as they are when it is not sure.
	Unwrap func([]string) []string
}

// ScreenState classifies the bottom of a plain or SGR-colored diagnostic capture.
// It cannot establish a provider's identity or approve a form, and it never
// authorizes input alone: Digest flush types to a resumed Codex before its
// first turn only when DigestFirstTurnBinding holds too.
func ScreenState(screen ports.Screen, rules ScreenRules) ports.DriverState {
	lines := strings.Split(strings.TrimRight(screenSGR.ReplaceAllString(screen.Text, ""), " \t\r\n"), "\n")
	if rules.Unwrap != nil {
		lines = rules.Unwrap(lines)
	}
	lines = lines[max(0, len(lines)-12):]
	for i, line := range lines {
		line = strings.Trim(strings.TrimSpace(line), "│")
		lines[i] = strings.Join(strings.Fields(line), " ")
	}
	if rules.QuestionAtEnd != nil && rules.QuestionAtEnd.MatchString(strings.Join(lines, "\n")) {
		return ports.DriverPrompt
	}
	for _, line := range lines {
		lower := strings.ToLower(line)
		for _, question := range rules.Questions {
			if strings.HasPrefix(lower, question) {
				return ports.DriverPrompt
			}
		}
	}
	for _, line := range lines {
		if rules.Busy != nil && rules.Busy.MatchString(line) {
			return ports.DriverBusy
		}
	}
	if rules.Prompts == nil {
		return ports.DriverIdle
	}
	for i := len(lines) - 1; i >= 0; i-- {
		line := lines[i]
		if strings.Trim(line, "─━╭╮╰╯┌┐└┘┏┓┗┛") == "" || rules.Footer(line) {
			continue
		}
		if slices.Contains(rules.Prompts, line) {
			return ports.DriverIdle
		}
		break
	}
	return ports.DriverUnknown
}

// InputState keeps the usual idle reading outside these drivers' own questions.
func InputState(name core.DriverName, screen ports.Screen) ports.DriverState {
	var rules ScreenRules
	switch name {
	case core.DriverAgy:
		rules.Questions = []string{"do you trust the files in this folder?", "how would you like to authenticate?"}
	case "pi":
		rules.Questions = []string{"trust this project?", "no models available. use /login to log in."}
	default:
		return ports.DriverIdle
	}
	return ScreenState(screen, rules)
}
