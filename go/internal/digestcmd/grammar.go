package digestcmd

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

type route string

const (
	memberRoute    route = ""
	globalRoute    route = "global"
	tickRoute      route = "tick"
	skillRoute     route = "skill"
	statusRoute    route = "status"
	decisionsRoute route = "decisions"
	usageRoute     route = "usage"
	reportRoute    route = "usage report"
)

const safeMillis uint64 = 9_007_199_254_740_991

type options struct {
	route    route
	help     bool
	version  bool
	operands []string
	values   map[string]string
}

type option struct {
	name  string
	value string
	check func(string) error
}

var autoCaps = []option{
	{"max-wait", "DURATION", checkMaxWait},
	{"max-count", "COUNT", countInRange(1, 100)},
}

var optionsByRoute = map[route][]option{
	memberRoute: autoCaps,
	globalRoute: autoCaps,
	tickRoute: {
		{"component-lease", "COMPONENT_LEASE", nil},
		{"component-until-ms", "COMPONENT_UNTIL_MS", countInRange(1, safeMillis)},
	},
	statusRoute: {
		{"window", "WINDOW", oneOf("24h", "7d", "30d", "lifetime")},
		{"max-buckets", "N", countInRange(1, 720)},
		{"json", "", nil},
	},
	decisionsRoute: {
		{"since", "SINCE", oneOf("24h", "7d", "30d")},
		{"report", "", nil},
		{"recompute", "INTERVAL", checkInterval},
		{"flush-count", "N", countInRange(1, 1_000_000)},
		{"json", "", nil},
	},
	reportRoute: {
		{"since", "SINCE", oneOf("24h", "7d", "30d")},
		{"from", "RFC3339", checkInstant},
		{"json", "", nil},
		{"csv", "TABLE", oneOf("usage", "credits", "exchange")},
	},
}

func parse(args []string) (options, error) {
	selected := options{values: make(map[string]string)}
	if len(args) == 0 || (len(args) == 1 && args[0] == "help") {
		selected.help = true
		return selected, nil
	}

	literal := false
	for len(args) != 0 {
		word := args[0]
		args = args[1:]
		switch {
		case !literal && word == "--":
			literal = true
		case !literal && (word == "-h" || word == "--help"):
			selected.help = true
			return selected, nil
		case !literal && selected.route == memberRoute && (word == "-V" || word == "--version"):
			selected.version = true
			return selected, nil
		case !literal && strings.HasPrefix(word, "--"):
			var err error
			args, err = selected.readOption(word, args)
			if err != nil {
				return selected, err
			}
		case !literal && strings.HasPrefix(word, "-") && word != "-":
			return selected, unexpected(word)
		case !literal && selected.route == memberRoute && len(selected.operands) == 0 && isSubcommand(route(word)):
			selected.route = route(word)
		case !literal && selected.route == usageRoute && word == "report":
			selected.route = reportRoute
		default:
			if err := selected.readOperand(word); err != nil {
				return selected, err
			}
		}
	}
	return selected, selected.validate()
}

func isSubcommand(name route) bool {
	switch name {
	case globalRoute, tickRoute, skillRoute, usageRoute, statusRoute, decisionsRoute:
		return true
	}
	return false
}

func (opts options) readOption(word string, args []string) ([]string, error) {
	name, value, inline := strings.Cut(word[2:], "=")
	for _, flag := range optionsByRoute[opts.route] {
		if flag.name != name {
			continue
		}
		label := "--" + name
		if opts.has(name) {
			return nil, fmt.Errorf("the argument '%s' cannot be used multiple times", label)
		}
		if flag.value == "" && inline {
			return nil, fmt.Errorf("unexpected value '%s' for '%s' found; no more were expected", value, label)
		}
		if flag.value != "" && !inline {
			if len(args) == 0 || strings.HasPrefix(args[0], "-") {
				return nil, fmt.Errorf("a value is required for '%s <%s>' but none was supplied", label, flag.value)
			}
			value, args = args[0], args[1:]
		}
		if flag.check != nil {
			if err := flag.check(value); err != nil {
				return nil, invalidValue(value, label+" <"+flag.value+">", err)
			}
		}
		opts.values[name] = value
		return args, nil
	}
	return nil, unexpected(word)
}

func (opts *options) readOperand(word string) error {
	switch {
	case opts.route == memberRoute && len(opts.operands) == 0:
	case opts.route == memberRoute && len(opts.operands) == 1:
		if word != "default" {
			if err := checkMode(word); err != nil {
				return invalidValue(word, "<DURATION|auto|off|default>", err)
			}
		}
	case opts.route == globalRoute && len(opts.operands) == 0:
		if word != "on" {
			if err := checkMode(word); err != nil {
				return invalidValue(word, "<on|off|auto|DURATION>", err)
			}
		}
	case opts.route == usageRoute:
		return fmt.Errorf("unrecognized subcommand '%s'", word)
	default:
		return unexpected(word)
	}
	opts.operands = append(opts.operands, word)
	return nil
}

func (opts options) has(name string) bool {
	_, ok := opts.values[name]
	return ok
}

func (opts options) validate() error {
	switch opts.route {
	case memberRoute:
		if len(opts.operands) == 0 {
			return missing("<MEMBER>", "<DURATION|auto|off|default>")
		}
		if len(opts.operands) == 1 {
			return missing("<DURATION|auto|off|default>")
		}
	case globalRoute:
		if len(opts.operands) == 0 {
			return missing("<on|off|auto|DURATION>")
		}
	case tickRoute:
		if opts.has("component-lease") && !opts.has("component-until-ms") {
			return missing("--component-until-ms <COMPONENT_UNTIL_MS>")
		}
		if opts.has("component-until-ms") && !opts.has("component-lease") {
			return missing("--component-lease <COMPONENT_LEASE>")
		}
	case statusRoute:
		if !opts.has("json") {
			return missing("--json")
		}
		if opts.has("max-buckets") && opts.values["window"] == "lifetime" {
			return errors.New("--max-buckets needs a recent --window: 24h, 7d or 30d")
		}
	case decisionsRoute:
		var required []string
		if opts.has("recompute") && !opts.has("report") {
			required = append(required, "--report")
		}
		if opts.has("flush-count") && !opts.has("recompute") {
			required = append(required, "--recompute <INTERVAL>")
		}
		if !opts.has("json") {
			required = append(required, "--json")
		}
		if len(required) != 0 {
			return missing(required...)
		}
	case usageRoute:
		return errors.New("'tmt digest usage' requires a subcommand but one was not provided")
	case reportRoute:
		if opts.has("json") && opts.has("csv") {
			return errors.New("the argument '--json' cannot be used with '--csv <TABLE>'")
		}
		if opts.has("from") && (opts.has("since") || opts.has("csv")) {
			conflict := "--since <SINCE>"
			if opts.has("csv") {
				conflict = "--csv <TABLE>"
			}
			return fmt.Errorf("the argument '--from <RFC3339>' cannot be used with '%s'", conflict)
		}
		if !opts.has("json") && !opts.has("csv") {
			return missing("<--json|--csv <TABLE>>")
		}
	}
	return nil
}

func missing(words ...string) error {
	return errors.New("the following required arguments were not provided:\n  " + strings.Join(words, "\n  "))
}

func unexpected(word string) error {
	return fmt.Errorf("unexpected argument '%s' found", word)
}

func invalidValue(value, label string, err error) error {
	return fmt.Errorf("invalid value '%s' for '%s': %w", value, label, err)
}

func oneOf(values ...string) func(string) error {
	return func(value string) error {
		if slices.Contains(values, value) {
			return nil
		}
		return errors.New("possible values: " + strings.Join(values, ", "))
	}
}

func countInRange(minimum, maximum uint64) func(string) error {
	return func(value string) error {
		count, err := strconv.ParseUint(value, 10, 64)
		if err != nil || count < minimum || count > maximum {
			return fmt.Errorf("expected a whole number from %d to %d", minimum, maximum)
		}
		return nil
	}
}

func checkMaxWait(value string) error {
	ms, ok := durationMillis(value)
	if !ok || ms < 30_000 || ms > 3_600_000 {
		return errors.New("The longest wait must be a duration from 30s to 1h (3600s)")
	}
	return nil
}

func checkMode(value string) error {
	if value == "auto" || value == "off" {
		return nil
	}
	return checkInterval(value)
}

func checkInterval(value string) error {
	if value == "auto" || value == "off" {
		return errors.New("auto and off cannot be recomputed; give a duration such as 20m")
	}
	if _, ok := durationMillis(value); !ok {
		return errors.New("Use a positive duration in ms/s/m/h/d, auto, off or default")
	}
	return nil
}

func checkInstant(value string) error {
	normalized := strings.ToUpper(value)
	instant, err := time.Parse(time.RFC3339Nano, normalized)
	if err != nil || instant.UnixMilli() < 0 || strings.ContainsRune(value, ',') ||
		(len(value) >= 6 && (value[len(value)-6] == '+' || value[len(value)-6] == '-') &&
			(value[len(value)-5:len(value)-3] > "23" || value[len(value)-2:] > "59")) {
		return errors.New("Use an RFC 3339 instant such as 2026-12-01T00:00:00+08:00")
	}
	return nil
}

// durationMillis accepts only exact positive whole milliseconds, as settings.rs does.
func durationMillis(value string) (uint64, bool) {
	number, unit := value, uint64(1000)
	for _, candidate := range []struct {
		suffix string
		ms     uint64
	}{{"ms", 1}, {"s", 1000}, {"m", 60_000}, {"h", 3_600_000}, {"d", 86_400_000}} {
		if prefix, ok := strings.CutSuffix(value, candidate.suffix); ok {
			number, unit = prefix, candidate.ms
			break
		}
	}
	whole, fraction, decimal := strings.Cut(number, ".")
	if !decimalDigits(whole) || (decimal && (len(fraction) > 9 || !decimalDigits(fraction))) {
		return 0, false
	}
	base, err := strconv.ParseUint(whole, 10, 64)
	if err != nil || base > safeMillis/unit {
		return 0, false
	}
	milliseconds := base * unit
	if decimal {
		digits, err := strconv.ParseUint(fraction, 10, 64)
		if err != nil {
			return 0, false
		}
		scale := uint64(1)
		for range len(fraction) {
			scale *= 10
		}
		digits *= unit
		if digits%scale != 0 {
			return 0, false
		}
		milliseconds += digits / scale
	}
	if milliseconds == 0 || milliseconds > safeMillis {
		return 0, false
	}
	return milliseconds, true
}

func decimalDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, digit := range text {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}
