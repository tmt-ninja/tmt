package cli

import (
	"context"
	"encoding/json/v2"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// processStartOptions reads the start options of a running agent from its own
// command line, without the words that TMT adds. It reports false when they
// cannot be read for certain.
func processStartOptions(ctx context.Context, root home.Root, driver core.DriverName, agent core.ProcessIncarnation) (core.StartOptions, bool) {
	observer := runtime.Observer{Process: process.Runner{}}
	argv, folder, ok := observer.Arguments(ctx, runtime.Incarnation{PID: int(agent.PID), Start: agent.StartIdentity})
	if !ok {
		return core.StartOptions{}, false
	}
	return startOptionsOf(root, driver, argv, folder)
}

// startedOptions reads them from an agent that TMT did not start itself, before
// its session is recorded: the agent is proven to run now, and can be gone
// right after. The answer keeps them in the transaction that records the
// session, so there is no recorded session whose options were missed.
func startedOptions(ctx context.Context, root home.Root, driver core.DriverName, agent core.ProcessIncarnation, binding core.Binding,
) func(tx ports.StoreTx, recorded bool, err error) error {
	launched := processAlive(ctx, binding.Session.LaunchOwner)
	found, ok := processStartOptions(ctx, root, driver, agent)
	if ok {
		_, err := found.Document()
		ok = err == nil // too long to keep, so not known
	}
	return func(tx ports.StoreTx, recorded bool, err error) error {
		if err != nil || !recorded || !ok {
			return err
		}
		stored, err := tx.Bindings().ReadStartOptions(binding.IdentityID, driver)
		if err != nil || stored.Options != nil && (launched || !learnsFrom(driver, *stored.Options, found)) {
			return err
		}
		return tx.Bindings().RecordStartOptions(binding.IdentityID, driver, found)
	}
}

// learnsFrom reports that a running agent has other options than the record.
func learnsFrom(driver core.DriverName, record, found core.StartOptions) bool {
	return !sameKept(driver, record, found) ||
		slices.ContainsFunc(found.Names, func(name string) bool { return !slices.Contains(record.Names, name) })
}

func startOptionsOf(root home.Root, driver core.DriverName, argv []string, folder string) (core.StartOptions, bool) {
	// An interpreter runs some tools: then the tool is the second word.
	tool := slices.IndexFunc(argv[:min(len(argv), 2)], func(word string) bool {
		name := filepath.Base(word)
		return strings.TrimSuffix(name, filepath.Ext(name)) == string(driver)
	})
	table, known := startOptionTables[driver]
	if tool < 0 || !known {
		return core.StartOptions{}, false
	}
	var typed []string
	for _, option := range table.split(argv[tool+1:]) {
		if driver == core.DriverCodex && option.name == "--remote" {
			// Its channel gave the options to another process.
			return core.StartOptions{}, false
		}
		if !addedByTMT(root, driver, option) {
			typed = append(typed, option.words...)
		}
	}
	found, _ := readStartOptions(driver, typed)
	if filepath.IsAbs(folder) {
		found.Folder = folder
	}
	return found, true
}

// addedByTMT reports an option that TMT itself gave. In doubt it is the person's.
func addedByTMT(root home.Root, driver core.DriverName, option startOption) bool {
	value := option.words[len(option.words)-1]
	if _, inline, ok := strings.Cut(option.words[0], "="); ok {
		value = inline
	}
	switch {
	case driver == core.DriverClaude && option.name == "--settings":
		var settings map[string]any
		return json.Unmarshal([]byte(value), &settings) == nil && len(settings) == 1 && onlyTMTHooks(settings["hooks"])
	case driver == core.DriverClaude && option.name == "--mcp-config":
		var config struct {
			Servers map[string]struct {
				Args []string `json:"args"`
			} `json:"mcpServers"`
		}
		return json.Unmarshal([]byte(value), &config) == nil && len(config.Servers) == 1 &&
			slices.Contains(config.Servers["tmt"].Args, "__channel-server")
	case driver == core.DriverClaude && option.name == "--dangerously-load-development-channels":
		return true
	case driver == core.DriverCodex && option.name == "--no-daemon":
		return true
	case driver == core.DriverCodex && strings.HasPrefix(value, "hooks={"):
		commands := codexHookCommand.FindAllStringSubmatch(value, -1)
		return len(commands) > 0 && !slices.ContainsFunc(commands, func(command []string) bool { return !tmtHook(command[1]) })
	case driver == "pi" && (option.name == "-e" || option.name == "--extension"):
		return strings.HasPrefix(value, root.Dir+string(filepath.Separator))
	}
	return false
}

var (
	codexHookCommand = regexp.MustCompile(`"?command"?\s*=\s*"((?:[^"\\]|\\.)*)"`)
	tmtHookCommand   = regexp.MustCompile(` __(hook|digest-hook|rule-hook) (claude|codex)( |$)`)
)

func tmtHook(command string) bool { return tmtHookCommand.MatchString(command) }

// onlyTMTHooks: every hook of these events runs TMT.
func onlyTMTHooks(value any) bool {
	events, ok := value.(map[string]any)
	if !ok || len(events) == 0 {
		return false
	}
	for _, event := range events {
		groups, ok := event.([]any)
		if !ok {
			return false
		}
		for _, entry := range groups {
			group, _ := entry.(map[string]any)
			hooks, ok := group["hooks"].([]any)
			if !ok {
				return false
			}
			for _, item := range hooks {
				hook, _ := item.(map[string]any)
				command, _ := hook["command"].(string)
				if !tmtHook(command) {
					return false
				}
			}
		}
	}
	return true
}
