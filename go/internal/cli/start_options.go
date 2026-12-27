package cli

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// optionTake is how many of the next words belong to an option.
type optionTake uint8

const (
	takesNone  optionTake = iota
	takesOne              // the next word, whatever it is
	takesMaybe            // the next word unless it begins with "-"
	takesMany             // every next word up to one that begins with "-"
)

// startOptionTable names the options of one tool, from its own help.
type startOptionTable struct {
	kept map[string]optionTake
	// config is the option that sets one key of the tool's configuration, and
	// configKept are the keys whose setting is kept.
	config, configKept []string
	// passing are the options that a later start does not miss: TMT gives them by
	// itself, or they are for one start or one conversation.
	passing map[string]optionTake
	others  map[string]optionTake
}

func optionSet(take optionTake, names string) map[string]optionTake {
	set := map[string]optionTake{}
	for _, name := range strings.Fields(names) {
		set[name] = take
	}
	return set
}

func optionSets(sets ...map[string]optionTake) map[string]optionTake {
	all := map[string]optionTake{}
	for _, set := range sets {
		for name, take := range set {
			all[name] = take
		}
	}
	return all
}

var startOptionTables = map[core.DriverName]startOptionTable{
	// claude 2.1.358
	core.DriverClaude: {
		kept: optionSets(
			optionSet(takesOne, "--permission-mode"),
			optionSet(takesMany, "--allowedTools --allowed-tools --disallowedTools --disallowed-tools --tools --add-dir"),
			optionSet(takesNone, `--dangerously-skip-permissions --allow-dangerously-skip-permissions --restricted
				--ax-screen-reader --bare --brief --chrome --disable-slash-commands --exclude-dynamic-system-prompt-sections --ide
				--no-chrome --safe-mode --strict-mcp-config --verbose`)),
		passing: optionSets(
			optionSet(takesOne, "--model --effort --session-id"),
			optionSet(takesOne, "--input-format --json-schema --max-budget-usd --output-format --permission-prompts --permission-prompt-tool"),
			optionSet(takesMaybe, "-r --resume --cloud --from-pr --teleport -w --worktree"),
			optionSet(takesMany, "--file"),
			optionSet(takesNone, `-c --continue --fork-session --allow-account-switch --bg --background --desktop --forward-subagent-text
				--include-hook-events --include-partial-messages --no-session-persistence -p --print --replay-user-messages --tmux
				-h --help -v --version`)),
		others: optionSets(
			optionSet(takesOne, `--agent --agents --append-system-prompt --append-system-prompt-file --autocompact --debug-file
				--environment --fallback-model -n --name --plugin-dir --plugin-url --remote-control-session-name-prefix
				--setting-sources --settings --system-prompt --system-prompt-file --system-prompt-snapshot`),
			optionSet(takesMaybe, "-d --debug --prompt-suggestions --remote-control"),
			optionSet(takesMany, "--betas --mcp-config")),
	},
	// codex-cli 0.180.0
	core.DriverCodex: {
		kept: optionSets(
			optionSet(takesOne, "-s --sandbox -a --ask-for-approval --add-dir"),
			optionSet(takesNone, `--full-auto --approve-for-me --dangerously-bypass-approvals-and-sandbox --no-alt-screen
				--no-daemon --oss --search --strict-config`)),
		config: []string{"-c", "--config"}, configKept: []string{"sandbox_mode", "approval_policy"},
		passing: optionSets(optionSet(takesOne, "-m --model"), optionSet(takesMany, "-i --image"),
			optionSet(takesNone, "--last --all --include-non-interactive --cloud --worktree -h --help -V --version")),
		others: optionSets(
			optionSet(takesOne, "--enable --disable --remote --remote-auth-token-env --env --local-provider -p --profile -C --cd"),
			// It lets hooks run that nobody approved, so only a person gives it.
			optionSet(takesNone, "--dangerously-bypass-hook-trust")),
	},
	// agy 1.6.4
	core.DriverAgy: {
		kept: optionSets(optionSet(takesOne, "--mode --add-dir"), optionSet(takesNone, "--sandbox --dangerously-skip-permissions --no-server --remote-agent --remote-control --server")),
		passing: optionSets(optionSet(takesOne, `--model -m --effort --conversation -r --resume -i --input-format --json-schema --output-format
			-p --print --print-timeout --prompt --prompt-interactive`), optionSet(takesNone, "-c --continue --disable-slash-commands --new-project")),
		others: optionSets(
			optionSet(takesOne, "--agent --hub-port --log-file --project --settings"),
			optionSet(takesNone, "--hub")),
	},
	// pi 1.10.0
	"pi": {
		kept: optionSets(optionSet(takesOne, "-t --tools -xt --exclude-tools"),
			optionSet(takesNone, `-nt --no-tools -nbt --no-builtin-tools -a --approve -na --no-approve -ne --no-extensions --no-mcp
				-ns --no-skills -np --no-prompt-templates --no-themes -nc --no-context-files --verbose --offline`)),
		passing: optionSets(optionSet(takesOne, "--model --thinking --session --session-id --fork --export --mode"),
			optionSet(takesMaybe, "--list-models"),
			optionSet(takesNone, "-c --continue -r --resume -p --print --no-session -h --help -v --version")),
		others: optionSets(
			optionSet(takesOne, `--provider --api-key --system-prompt --append-system-prompt --session-dir --agent-dir -n --name
				--models -e --extension --skill --prompt-template --theme --use-theme --tui-mode`)),
	},
}

// optionKind is what TMT does with an option of a tool.
type optionKind int

const (
	optionUnknown optionKind = iota
	optionKept
	optionPassing
	optionNamed
)

// startOption is one option of a command line with the words that it takes.
type startOption struct {
	name  string
	kind  optionKind
	take  optionTake
	words []string
}

// open reports an option that would also take the words after it.
func (o startOption) open() bool {
	return o.take == takesMany && !strings.Contains(o.words[0], "=")
}

// split reads the options up to "--". Other words are no option's.
func (t startOptionTable) split(args []string) []startOption {
	found, _ := t.sort(args)
	return found
}

// sort also returns the words that belong to no option, in their order.
func (t startOptionTable) sort(args []string) (found []startOption, rest []string) {
	for at := 0; at < len(args); {
		word := args[at]
		if word == "--" {
			return found, append(rest, args[at:]...)
		}
		if len(word) < 2 || word[0] != '-' {
			rest = append(rest, word)
			at++
			continue
		}
		name, inline, hasInline := strings.Cut(word, "=")
		option := startOption{name: name}
		if take, ok := t.kept[name]; ok {
			option.take, option.kind = take, optionKept
		} else if take, ok := t.passing[name]; ok {
			option.take, option.kind = take, optionPassing
		} else if take, ok := t.others[name]; ok {
			option.take, option.kind = take, optionNamed
		} else if slices.Contains(t.config, name) {
			option.take, option.kind = takesOne, optionNamed
		}
		end := at + 1
		if !hasInline && option.kind != optionUnknown {
			end = min(option.take.end(args, end), len(args))
		}
		option.words = args[at:end]
		if slices.Contains(t.config, name) {
			setting := inline
			if !hasInline && end > at+1 {
				setting = args[end-1]
			}
			key, _, _ := strings.Cut(setting, "=")
			switch key = strings.TrimSpace(key); {
			case key == "approvals_reviewer" && core.CodexReviewer(setting) != "", slices.Contains(t.configKept, key):
				option.kind = optionKept
			case key == "model" || key == "model_reasoning_effort":
				option.kind = optionPassing
			}
		}
		found = append(found, option)
		at = end
	}
	return found, rest
}

// withoutStartOptions leaves the words that say how this one start begins:
// its model, its session and its prompt.
func withoutStartOptions(driver core.DriverName, args []string) []string {
	table, known := startOptionTables[driver]
	if !known {
		return args
	}
	options, rest := table.sort(args)
	var words []string
	for _, option := range options {
		if option.kind != optionKept && option.kind != optionNamed {
			words = append(words, option.words...)
		}
	}
	return append(words, rest...)
}

// readStartOptions sorts the words of a tool's command line, without the tool
// itself. It reports false for a tool whose options TMT does not know.
func readStartOptions(driver core.DriverName, args []string) (core.StartOptions, bool) {
	table, known := startOptionTables[driver]
	if !known {
		return core.StartOptions{}, false
	}
	var found core.StartOptions
	for _, option := range table.split(args) {
		switch option.kind {
		case optionKept:
			found.Kept = append(found.Kept, option.words...)
		case optionNamed:
			if !slices.Contains(found.Names, option.name) {
				found.Names = append(found.Names, option.name)
			}
		case optionUnknown:
			found.Unknown++
		}
	}
	return found, true
}

// presetOptions are the words of a person's launch preset for the named options,
// and with passing also for the ones that TMT does not keep by design.
func presetOptions(driver core.DriverName, preset, names []string, passing bool) (words, found []string) {
	for _, option := range startOptionTables[driver].split(preset) {
		switch {
		case option.kind == optionNamed && slices.Contains(names, option.name):
			found = append(found, option.name)
		case option.kind != optionPassing || !passing:
			continue
		}
		words = append(words, option.words...)
	}
	return words, found
}

// end is the place after the words that an option takes from at on.
func (t optionTake) end(args []string, at int) int {
	switch {
	case t == takesNone || at >= len(args):
		return at
	case t == takesOne:
		return at + 1
	}
	for at < len(args) && !strings.HasPrefix(args[at], "-") {
		at++
		if t == takesMaybe {
			break
		}
	}
	return at
}

// giveStartOptions puts the kept words into the command line of a later start.
// from is the folder in which they were typed and dir the one of this start. It
// reports false when a word would mean something else than it did. preset are
// words of the person's launch preset, which are given as they are.
func giveStartOptions(driver core.DriverName, kept, preset []string, from, dir string, args []string) ([]string, bool) {
	if len(kept)+len(preset) == 0 {
		return args, true
	}
	table, known := startOptionTables[driver]
	if !known {
		return nil, false
	}
	stop := slices.Index(args, "--")
	if stop < 0 {
		stop = len(args)
	}
	var given []string
	open := false // the last option takes every word up to the next option
	for at := 0; at < len(kept); {
		name, inline, hasInline := strings.Cut(kept[at], "=")
		take, listed := table.kept[name]
		if !listed && slices.Contains(table.config, name) {
			take, listed = takesOne, true
		}
		if !listed {
			return nil, false
		}
		words := []string{kept[at]}
		at++
		if !hasInline {
			end := take.end(kept, at)
			if end > len(kept) || take != takesNone && end == at {
				return nil, false
			}
			words, at = append(words, kept[at:end]...), end
		}
		if take == takesNone && slices.Contains(args[:stop], name) {
			continue // TMT gives this switch by itself
		}
		if name == "--add-dir" && from != dir {
			values := words[1:]
			if hasInline {
				values = []string{inline}
			}
			for i, value := range values {
				if filepath.IsAbs(value) {
					continue
				}
				if !filepath.IsAbs(from) {
					return nil, false
				}
				// Not cleaned: ".." after a link has to lead where it led.
				values[i] = from + string(filepath.Separator) + value
			}
			if hasInline {
				words[0] = name + "=" + values[0]
			}
		}
		given, open = append(given, words...), take == takesMany && !hasInline
	}
	if options := table.split(preset); len(options) > 0 {
		given, open = append(given, preset...), options[len(options)-1].open()
	}
	// They come first, so that an option of TMT ends a list of values. A
	// subcommand of Codex stays before them.
	at := 0
	if driver == core.DriverCodex && len(args) > 0 && args[0] == "resume" {
		at = 1
	}
	if open && at < len(args) && !strings.HasPrefix(args[at], "-") {
		return nil, false
	}
	return slices.Concat(args[:at], given, args[at:]), true
}
