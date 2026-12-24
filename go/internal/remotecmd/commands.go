package remotecmd

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type command struct {
	name, action string
	words        []string
	flags        map[string]string
	json         bool
	policy       remoteprotocol.OwnerPolicy
	since        uint64
	root         string
	client       control.Client
	out, stderr  *os.File
}

func (c command) has(key string) bool         { _, ok := c.flags[key]; return ok }
func (c command) terminal() clistyle.Terminal { return clistyle.OutputTerminal(c.out, c.json, nil) }
func (c command) detail(title string, fields ...clistyle.DetailField) error {
	return clistyle.WriteDetail(c.out, c.terminal(), title, fields)
}
func inputError(s string) error { return remoteprotocol.NewError("REMOTE_INPUT_INVALID", s) }

func memberArity(action string) int {
	if action == "" {
		return 0
	}
	for _, item := range memberCommands {
		if action == item.action {
			return len(strings.Fields(item.operands))
		}
	}
	return -1
}

func machineAction(action string) bool {
	return slices.Contains([]string{"rename-machine", "remove-machine", "designate", "undesignate"}, action)
}

func (c command) option(k string) (allowed, value bool) {
	switch k {
	case "json":
		return c.name != "launch" && c.name != "on", false
	case "open", "no-open":
		return c.name == "open" || c.name == "launch" || c.name == "pair" || k == "no-open" && c.name == "restart", false
	case "output":
		return c.name == "backup", true
	case "since":
		return c.name == "diagnostics", true
	case "talk", "hold":
		return c.name == "pair", false
	case "name", "agents", "expires":
		return c.name == "pair", true
	case "cursor", "limit":
		return c.name == "members" && (c.action == "" || c.action == "machines"), true
	case "member-revision":
		return c.name == "members" && c.action != "" && c.action != "machines", true
	case "grant-revision":
		return machineAction(c.action), true
	}
	return false, false
}

func unexpectedOption(name, arg string) error {
	spec, _ := helpFor(name)
	return fmt.Errorf("unexpected argument '%s' found\n\nUsage: %s %s", clistyle.Escape(arg), spec.Program, spec.Usage)
}

func requiredOption(name, required, flags string) error {
	return fmt.Errorf("the following required arguments were not provided:\n  %s\n\nUsage: %s %s %s", required, program, name, flags)
}

func conflictingOptions(name, first, second string) error {
	return fmt.Errorf("the argument '%s' cannot be used with '%s'\n\nUsage: %s %s %s", first, second, program, name, first)
}

func missingOptionValue(key string) error {
	label := key + " <" + strings.TrimPrefix(key, "--") + ">"
	if key == "--agents" {
		label += "..."
	}
	return fmt.Errorf("a value is required for '%s' but none was supplied", label)
}

func parseCommand(args []string) (command, error) {
	c := command{name: args[0], flags: map[string]string{}}
	bad := fmt.Errorf("invalid %s options", c.name)
	seen := map[string]bool{}
	literal := false
	for i := 1; i < len(args); i++ {
		a := args[i]
		if !literal && a == "--" {
			literal = true
			continue
		}
		if literal || !strings.HasPrefix(a, "-") || a == "-" {
			if c.name == "members" && c.action == "" {
				if memberArity(a) < 0 || a == "" {
					return c, bad
				}
				c.action = a
				clear(seen)
			} else {
				c.words = append(c.words, a)
			}
			continue
		}
		key, attached, eq := strings.Cut(a, "=")
		k, ok := strings.CutPrefix(key, "--")
		allowed, value := c.option(k)
		if !ok || !allowed || eq && !value {
			return c, unexpectedOption(c.name, key)
		}
		if seen[k] {
			return c, fmt.Errorf("the argument '%s' cannot be used multiple times", key)
		}
		if c.name == "pair" && k == "open" && seen["no-open"] {
			return c, conflictingOptions(c.name, "--no-open", key)
		}
		if c.name == "pair" && k == "no-open" && seen["open"] {
			return c, conflictingOptions(c.name, "--open", key)
		}
		seen[k] = true
		if value && !eq {
			i++
			if i == len(args) || k != "cursor" && strings.HasPrefix(args[i], "-") {
				return c, missingOptionValue(key)
			}
			attached = args[i]
		}
		c.flags[k] = attached
		switch k {
		case "agents":
			c.policy.Agents = strings.Split(attached, ",")
			for !eq && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				c.policy.Agents = append(c.policy.Agents, strings.Split(args[i], ",")...)
			}
			slices.Sort(c.policy.Agents)
		case "limit", "member-revision", "grant-revision":
			n, err := strconv.ParseUint(attached, 10, 64)
			if err != nil || k == "limit" && (n < 1 || n > remotestore.ManagementPageLimit) {
				return c, fmt.Errorf("invalid value '%s' for '%s <%s>'", clistyle.Escape(attached), key, k)
			}
			c.flags[k] = strconv.FormatUint(n, 10)
		}
	}
	c.json = c.has("json")
	n := len(c.words)
	switch c.name {
	case "backup":
		if n != 1 || c.words[0] != "objects" || c.flags["output"] == "" || !c.json {
			return c, fmt.Errorf("usage: %s backup objects --output FILE --json", program)
		}
	case "open":
		if n > 1 {
			return c, bad
		}
		if n == 0 {
			c.words = []string{"/remote/"}
		}
	case "launch", "approve", "cancel":
		if n != 1 {
			return c, bad
		}
	case "settings":
		if n != 0 && (n != 2 || !slices.Contains([]string{"open", "sessions-per-device", "remote-name"}, c.words[0])) {
			return c, bad
		}
	case "members":
		if n != memberArity(c.action) || c.action == "sending" && c.words[1] != "on" && c.words[1] != "off" {
			return c, bad
		}
	default:
		if n != 0 {
			return c, bad
		}
	}
	if c.name == "diagnostics" {
		s := "30m"
		if c.has("since") {
			s = c.flags["since"]
		}
		ms, ok := durationMS(s, 86400000, false)
		if !ok {
			return c, fmt.Errorf("use a positive duration in s, m or h, up to 24h")
		}
		c.since = ms
	}
	if c.name == "pair" {
		c.policy.Talk, c.policy.Hold = c.has("talk"), c.has("hold")
		if !c.policy.Talk && (c.policy.Hold || c.has("agents")) {
			flags := "--talk"
			if c.policy.Hold {
				flags += " --hold"
			}
			if c.has("agents") {
				flags += " --agents <agents>..."
			}
			return c, requiredOption("pair", "--talk", flags)
		}
		if name, ok := c.flags["name"]; ok {
			c.policy.Name = &name
		}
		if !c.has("expires") {
			c.flags["expires"] = "never"
		}
	}
	return c, nil
}

func durationMS(s string, max uint64, grant bool) (uint64, bool) {
	if len(s) < 2 {
		return 0, false
	}
	unit := s[len(s)-1]
	factor := map[byte]uint64{'s': 1000, 'm': 60000, 'h': 3600000, 'd': 86400000}[unit]
	digits := s[:len(s)-1]
	if factor == 0 || unit == 'd' && !grant || grant && digits[0] == '0' {
		return 0, false
	}
	if !grant {
		digits = strings.TrimPrefix(digits, "+")
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil || n == 0 || n > max/factor {
		return 0, false
	}
	return n * factor, true
}

func expiry(s string, now uint64) (*uint64, error) {
	if s == "never" {
		return nil, nil
	}
	const max = 1<<53 - 1
	ms, ok := durationMS(s, max, true)
	if !ok || now > max-ms {
		return nil, inputError("--expires must be never or a positive integer followed by s, m, h or d (for example 1h or 7d).")
	}
	end := now + ms
	return &end, nil
}

func (c command) execute() error {
	interactive := clistyle.DetectInteraction(c.json, os.Stdin, c.out, c.stderr).Prompt() == clistyle.Interactive
	switch c.name {
	case "members":
		if c.action != "" && c.action != "machines" && (c.has("cursor") || c.has("limit")) {
			return inputError("Nothing was changed: --cursor and --limit belong to the lists tmt remote members and tmt remote members machines.")
		}
	case "pair":
		if err := c.policy.Validate(); err != nil {
			return inputError(err.Error())
		}
		if _, err := expiry(c.flags["expires"], 0); err != nil {
			return err
		}
		if !c.json && !interactive {
			return remoteprotocol.NewError("REMOTE_CONFIRMATION_REQUIRED", "No device was paired, because a person must compare the words of the device and confirm them. Run tmt remote pair in a terminal; a program that asks the person itself uses --json.")
		}
	case "on":
		if !interactive {
			return remoteprotocol.NewError("REMOTE_CONFIRMATION_REQUIRED", "Remote was not turned on, because only a person may do that. Run tmt remote on in a terminal and answer the question.")
		}
	case "approve", "cancel":
		if !remoteprotocol.CoreID(c.words[0]) {
			return inputError("Nothing was changed: " + c.words[0] + " is not the ID of a held message. Use the ID that the held message shows.")
		}
		if c.name == "approve" && !c.json && !interactive {
			return remoteprotocol.NewError("REMOTE_CONFIRMATION_REQUIRED", "The message was not sent, because a person must read it and confirm it. Run tmt remote approve "+c.words[0]+" in a terminal; a program that asks the person itself uses --json.")
		}
	}
	root, err := discoveryRoot()
	if err != nil {
		if c.name == "restart" {
			return c.restartResult("unconfirmed", "unknown", nil)
		}
		return err
	}
	c.root = root
	c.client = control.Client{Directory: filepath.Join(root, "remote")}
	ctx := context.Background()
	switch c.name {
	case "open", "launch", "pair":
		if err := remotestore.CheckAccess(root); err != nil {
			return err
		}
	}
	if c.name == "open" && door.ValidOpen(c.words[0]) || c.name == "pair" {
		if err := c.ensureServing(ctx); err != nil {
			return err
		}
	}
	switch c.name {
	case "on":
		return c.turnOn()
	case "off":
		return c.turnOff(ctx)
	case "backup":
		backup, err := remotestore.BackupObjects(ctx, root, c.flags["output"])
		if err != nil {
			return remoteprotocol.NewError("REMOTE_BACKUP_FAILED", err.Error())
		}
		return writeJSON(c.out, backup)
	case "settings":
		return c.settings()
	case "open", "launch":
		return c.openPage(ctx)
	case "diagnostics":
		report, err := c.client.Diagnostics(ctx, c.since)
		if err != nil {
			return err
		}
		if c.json {
			return writeJSON(c.out, report)
		}
		b, err := json.Marshal(report, json.Deterministic(true), jsontext.WithIndent("  "))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(c.out, string(b))
		return err
	case "restart":
		return c.restart(ctx)
	case "members":
		return c.members(ctx)
	default:
		return c.ownerStream(ctx)
	}
}
