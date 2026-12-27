package ops

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Host launch templates (launch.rs, config/launch.rs): how a host starts a
// new member's session.

// LaunchHost is one host Core publishes, with its launch argv when usable.
type LaunchHost struct {
	Name, State string
	Argv        []string
}

func (h LaunchHost) Eligible() bool {
	return (h.State == "builtin" || h.State == "ok") && h.Argv != nil
}

// LaunchHosts reads Core's host template document.
func LaunchHosts(document any) ([]LaunchHost, string) {
	if Encode(Path(document, "version")) != "1" {
		return nil, "Unsupported host template version."
	}
	listed, ok := Arr(Path(document, "hosts"))
	if !ok {
		return nil, "Host templates unavailable."
	}
	var hosts []LaunchHost
	for _, host := range listed {
		name, ok := Str(Path(host, "host"))
		if !ok || name == "" || strings.IndexFunc(name, isControl) >= 0 {
			return nil, "Invalid host name."
		}
		for _, seen := range hosts {
			if seen.Name == name {
				return nil, "Duplicate host template."
			}
		}
		state, ok := Str(Path(host, "state"))
		if !ok {
			return nil, "Missing host state."
		}
		object, _ := host.(*Object)
		if object == nil || !object.Has("launch") {
			return nil, "Missing launch observation."
		}
		var argv []string
		if launch := object.Get("launch"); launch != nil {
			if state != "builtin" && state != "ok" {
				return nil, "Unavailable host published a launch template."
			}
			slots, ok := Arr(Path(launch, "placeholders"))
			has := func(slot string) bool {
				for _, item := range slots {
					if item == slot {
						return true
					}
				}
				return false
			}
			if !ok || len(slots) != 2 || !has("session") || !has("command") {
				return nil, "Unknown launch placeholders."
			}
			words, problem := launchWords(Path(launch, "argv"))
			if problem != "" {
				return nil, problem
			}
			if problem := ValidateLaunch(words); problem != "" {
				return nil, problem
			}
			argv = words
		}
		hosts = append(hosts, LaunchHost{name, state, argv})
	}
	return hosts, ""
}

func launchWords(value any) ([]string, string) {
	items, ok := Arr(value)
	if !ok {
		return nil, "Launch argv must be a JSON array."
	}
	words := make([]string, len(items))
	for i, item := range items {
		word, ok := item.(string)
		if !ok {
			return nil, "Launch argv words must be strings."
		}
		words[i] = word
	}
	return words, ""
}

// ValidateLaunch checks a launch argv: literal program, whole-word slots.
func ValidateLaunch(argv []string) string {
	total := 0
	for _, word := range argv {
		total += len(word)
	}
	bad := len(argv) < 2 || len(argv) > 16 || total > 4096
	for _, word := range argv {
		bad = bad || word == "" || len(word) > 1024 || strings.IndexFunc(word, isControl) >= 0
	}
	if bad {
		return "Launch argv requires 2–16 nonempty words, at most 1024 bytes each and 4096 total, without control characters."
	}
	if strings.ContainsAny(argv[0], "{}") || strings.HasPrefix(argv[0], "-") {
		return "Launch program must be literal."
	}
	commands, sessions := 0, 0
	for _, word := range argv {
		if word == "{command}" {
			commands++
		}
		if word == "{session}" {
			sessions++
		}
	}
	if commands != 1 || sessions == 0 {
		return "Launch argv needs exactly one whole {command} word and at least one whole {session} word."
	}
	for _, word := range argv {
		if strings.Contains(word, "{command}") && word != "{command}" || strings.Contains(word, "{session}") && word != "{session}" {
			return "Launch slots must occupy whole argv words."
		}
		// Host scripts may hold other braces (#{pane_id}); only a whole
		// unknown placeholder is ambiguous.
		if len(word) >= 2 && word[0] == '{' && word[len(word)-1] == '}' && word != "{session}" && word != "{command}" &&
			strings.IndexFunc(word[1:len(word)-1], func(c rune) bool {
				return !(c < 0x80 && (c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'))
			}) < 0 {
			return "Unknown whole-word launch placeholder."
		}
	}
	return ""
}

// New external hosts take session labels. Herdr keeps its existing
// non-selectable session argument and tmux-compatible validation.
func externalSession(host string) bool {
	return host != "" && host != tmuxHost && host != builtInHost && host != "herdr"
}

// FillLaunch puts the session and command into their whole-word slots.
func FillLaunch(host string, argv []string, session, command string) ([]string, string) {
	if session == "" || strings.IndexFunc(session, isControl) >= 0 {
		return nil, "Enter a session name without control characters."
	}
	if !externalSession(host) && strings.ContainsAny(session, ".:") {
		return nil, "This host requires a session name without '.' or ':'."
	}
	// A copy-only host has no argv but still needs a valid session.
	if argv == nil {
		return nil, ""
	}
	if problem := ValidateLaunch(argv); problem != "" {
		return nil, problem
	}
	filled := make([]string, len(argv))
	for i, word := range argv {
		switch {
		case word == "{session}":
			filled[i] = session
		case word == "{command}" && command != "":
			filled[i] = command
		case word == "{command}":
			return nil, "Missing launch value."
		default:
			filled[i] = word
		}
	}
	return filled, ""
}

// ShellWord is clistyle.ShellWord.
func ShellWord(word string) string { return clistyle.ShellWord(word) }

// ShellLine is clistyle.ShellLine.
func ShellLine(words []string) string { return clistyle.ShellLine(words) }

// DisplayExecutable is "tmt" when PATH's first executable tmt is selected.
func DisplayExecutable(selected, search string) string {
	for _, directory := range filepath.SplitList(search) {
		path := filepath.Join(directory, "tmt")
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
			continue
		}
		a, aerr := sys.FingerprintPath(path)
		b, berr := sys.FingerprintPath(selected)
		if aerr == nil && berr == nil && a.Device == b.Device && a.Inode == b.Inode {
			return "tmt"
		}
		break
	}
	return selected
}

// LaunchOverride is [launch.<host>] argv, validated.
func (c *Config) LaunchOverride(host string) ([]string, *SquadError) {
	launch := c.document.Get("launch")
	if launch == nil {
		return nil, nil
	}
	hosts, ok := TableLike(launch)
	if !ok {
		return nil, invalidConfig("launch must be a table of host overrides.")
	}
	entry := hosts.Get(host)
	if entry == nil {
		return nil, nil
	}
	table, ok := TableLike(entry)
	if !ok {
		return nil, invalidConfig("Each launch host override must be a table.")
	}
	item := table.Get("argv")
	if item == nil {
		return nil, nil
	}
	items, ok := item.([]any)
	if !ok {
		return nil, invalidConfig("Launch argv must be an array.")
	}
	words := make([]string, len(items))
	for i, value := range items {
		word, ok := value.(string)
		if !ok {
			return nil, invalidConfig("Launch argv words must be strings.")
		}
		words[i] = word
	}
	if problem := ValidateLaunch(words); problem != "" {
		return nil, invalidConfig(problem)
	}
	return words, nil
}
