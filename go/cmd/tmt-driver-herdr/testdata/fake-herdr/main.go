// Fake Herdr CLI and ps for the companion executable pair.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func main() { os.Exit(herdrFixture()) }

// The stand-ins run only through a PATH private to the companion. Their state
// and argv receipt live under its private HOME, even when a case refuses.
func herdrFixture() int {
	path := os.Getenv("HOME")
	socket := os.Getenv("HERDR_SOCKET_PATH")
	if !filepath.IsAbs(path) || os.Getenv("TMT_DRIVER_CALL") != "" ||
		(socket != "" && socket != filepath.Join(path, "socket")) {
		return 99
	}
	args := os.Args[1:]
	command := filepath.Base(os.Args[0])
	log, err := os.OpenFile(filepath.Join(path, "calls.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return 99
	}
	if json.NewEncoder(log).Encode(append([]string{command, socket}, args...)) != nil || log.Close() != nil {
		return 99
	}
	statePath := filepath.Join(path, "herdr.json")
	var state fixtureState
	raw, err := os.ReadFile(statePath)
	if err != nil || json.Unmarshal(raw, &state) != nil {
		return 99
	}
	save := func() int {
		doc, err := json.Marshal(state)
		if err != nil || os.WriteFile(statePath, doc, 0600) != nil {
			return 99
		}
		return 0
	}
	result := func(value any) int {
		if json.NewEncoder(os.Stdout).Encode(map[string]any{"result": value}) != nil {
			return 99
		}
		return 0
	}
	refusal := func(code, message string) int {
		_ = json.NewEncoder(os.Stderr).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
		return 1
	}
	if command == "ps" {
		if os.Getenv("LC_ALL") != "C" {
			return 99
		}
		switch strings.Join(args, " ") {
		case "-o ppid= -p 20":
			fmt.Fprintln(os.Stdout, " 10 ")
		case "-o lstart= -p 10":
			fmt.Fprintln(os.Stdout, "Wed Dec  9  12:00:00 2026")
		default:
			return 99
		}
		return 0
	}
	pane := map[string]any{
		"pane_id": "w1:p2E", "terminal_id": "term_worker", "foreground_cwd": "/fixture",
		"tokens": state.Tokens, "focused": true,
	}
	switch {
	case slices.Equal(args, []string{"status", "server", "--json"}):
		return printFixture(map[string]any{"running": true, "version": state.Version, "socket": filepath.Join(path, "socket")})
	case slices.Equal(args, []string{"pane", "list"}):
		return result(map[string]any{"panes": []any{pane}})
	case slices.Equal(args, []string{"pane", "get", "w1:p2E"}):
		return result(map[string]any{"pane": pane})
	case slices.Equal(args, []string{"pane", "get", "w9:p9"}):
		return refusal("pane_not_found", "pane closed")
	case slices.Equal(args, []string{"pane", "process-info", "--pane", "w1:p2E"}):
		return result(map[string]any{"process_info": map[string]any{"shell_pid": 20, "foreground_processes": []any{map[string]string{"name": "sh"}}}})
	case slices.Equal(args, []string{"agent", "list"}):
		return result(map[string]any{"agents": []any{map[string]any{"terminal_id": "term_worker", "name": state.Name}}})
	case slices.Equal(args, []string{"agent", "prompt", "w1:p2E", "blocked"}):
		return refusal("agent_blocked", "waiting")
	case slices.Equal(args, []string{"agent", "prompt", "w1:p2E", "first\nsecond"}):
		state.Input = append(state.Input, args[3])
		return save()
	case slices.Equal(args, []string{"pane", "read", "w1:p2E", "--source", "recent", "--lines", "2", "--format", "text"}):
		fmt.Fprint(os.Stdout, "one\ntwo\n")
		return 0
	case slices.Equal(args, []string{"pane", "send-keys", "w1:p2E", "Enter"}):
		if state.EnterGone {
			return refusal("pane_not_found", "pane closed")
		}
		state.Input = append(state.Input, "Enter")
		return save()
	case len(args) == 4 && slices.Equal(args[:3], []string{"pane", "send-text", "w1:p2E"}):
		state.Input = append(state.Input, args[3])
		return save()
	case len(args) == 4 && slices.Equal(args[:3], []string{"agent", "rename", "w1:p2E"}):
		state.Name = &args[3]
		if args[3] == "--clear" {
			state.Name = nil
		}
		return save()
	case len(args) >= 5 && len(args)%2 == 1 &&
		slices.Equal(args[:5], []string{"pane", "report-metadata", "w1:p2E", "--source", "tmt"}):
		for i := 5; i < len(args); i += 2 {
			switch args[i] {
			case "--token":
				key, value, ok := strings.Cut(args[i+1], "=")
				if !ok {
					return 99
				}
				state.Tokens[key] = value
			case "--clear-token":
				delete(state.Tokens, args[i+1])
			default:
				return 99
			}
		}
		return save()
	default:
		return 99
	}
}

func printFixture(value any) int {
	if json.NewEncoder(os.Stdout).Encode(value) != nil {
		return 99
	}
	return 0
}

type fixtureState struct {
	Version   string
	Tokens    map[string]string
	Name      *string
	Input     []string
	EnterGone bool
}
