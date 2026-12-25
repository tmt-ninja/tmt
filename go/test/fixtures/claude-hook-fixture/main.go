// Model-free Claude-shaped parent for private hook and channel fixtures.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

type step struct {
	Args         []string
	Input        json.RawMessage
	Measure      bool
	SharedCodex  bool
	WaitForFlush *flushWait
	Checkpoint   string
	CodexReply   string
}

type flushWait struct {
	Node, Script, Directory string
}

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}

func run(args []string) (int, error) {
	if mock, ok := os.LookupEnv("TMT_TEST_CLAUDE_MOCK"); ok {
		index := slices.Index(args, "--mcp-config")
		if _, native := os.LookupEnv("TMT_TEST_CLAUDE_NATIVE_CHANNEL"); native && index >= 0 {
			return channelMock(args, index, mock)
		}
		cmd := mockCommand(mock, args)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return childExit(cmd.Run(), cmd)
	}

	if len(args) > 0 && args[0] == "app-server" {
		args = args[1:]
	}
	var config map[string]any
	args, err := scriptedLaunchOptions(args, &config)
	if err != nil {
		return 1, err
	}
	listen := len(args) > 0 && args[len(args)-1] == "--listen"
	if listen {
		args = args[:len(args)-1]
	}
	if len(args) != 3 {
		return 1, errors.New("fixture requires CLI, scenario and report paths")
	}
	if err := runScenario(args[0], args[1], args[2], listen, config); err != nil {
		return 1, err
	}
	return 0, nil
}

func scriptedLaunchOptions(args []string, config *map[string]any) ([]string, error) {
	if len(args) > 0 && args[0] == "--no-daemon" {
		args = args[1:]
		if len(args) > 0 && args[0] == "--add-dir" {
			if len(args) < 2 || !filepath.IsAbs(args[1]) {
				return nil, errors.New("managed Codex state root must be absolute")
			}
			args = args[2:]
		}
	}
	if len(args) < 2 {
		return args, nil
	}
	option, value := args[len(args)-2], args[len(args)-1]
	switch option {
	case "--settings":
		if err := json.Unmarshal([]byte(value), config); err != nil || *config == nil {
			return nil, errors.New("session settings must be an object")
		}
	case "--add-dir":
		// A managed Antigravity launch appends its writable Core state root.
		if !filepath.IsAbs(value) {
			return nil, errors.New("managed Antigravity state root must be absolute")
		}
	case "-c":
		if err := toml.Unmarshal([]byte(value), config); err != nil {
			return nil, err
		}
		if _, ok := (*config)["hooks"].(map[string]any); !ok {
			return nil, errors.New("session override must contain hooks")
		}
	default:
		return args, nil
	}
	return args[:len(args)-2], nil
}

func runScenario(executable, scenario, report string, listen bool, config map[string]any) error {
	source, err := os.ReadFile(scenario)
	if err != nil {
		return err
	}
	var steps []step
	if err := json.Unmarshal(source, &steps); err != nil {
		return err
	}
	trace := os.Getenv("TMT_TEST_HOOK_TRACE")
	started := time.Now()
	results := make([]map[string]any, 0, len(steps))
	for index, step := range steps {
		if len(step.Args) == 2 && step.Args[0] == "__rule-hook" && !hasRuleHook(config, executable, step.Args[1]) {
			return errors.New("missing or ambiguous managed shell rule hook")
		}
		if step.Checkpoint != "" {
			if err := os.WriteFile(step.Checkpoint, []byte("ready"), 0o666); err != nil {
				return err
			}
			if err := traceEvent(trace, started, map[string]any{"step": index, "checkpoint": step.Checkpoint, "state": "ready"}); err != nil {
				return err
			}
			if err := waitCheckpoint(step.Checkpoint); err != nil {
				return err
			}
		}
		if err := traceEvent(trace, started, map[string]any{"step": index, "state": "running", "args": step.Args}); err != nil {
			return err
		}
		result, err := runStep(executable, step)
		if err != nil {
			return fmt.Errorf("fixture step %d: %w", index, err)
		}
		if err := traceEvent(trace, started, map[string]any{"step": index, "state": "finished", "result": result}); err != nil {
			return err
		}
		results = append(results, result)
	}
	if err := writeJSONWithRename(report, extension(report, ".pending"), results); err != nil {
		return err
	}
	if !listen {
		return nil
	}
	lines, err := receiveDelivery(os.Stdin)
	if err != nil {
		return err
	}
	if err := writeJSONWithRename(extension(report, ".input.json"), extension(report, ".input.pending"), lines); err != nil {
		return err
	}
	if len(steps) == 0 || steps[0].CodexReply == "" {
		return nil
	}
	var start struct {
		Session string `json:"session_id"`
	}
	if err := json.Unmarshal(steps[0].Input, &start); err != nil || start.Session == "" {
		return errors.New("Codex delivery requires a SessionStart")
	}
	// Run both callbacks under the same foreground process that announced the session.
	for _, event := range []map[string]string{
		{"hook_event_name": "UserPromptSubmit", "prompt": strings.Join(lines, "\n")},
		{"hook_event_name": "Stop", "last_assistant_message": steps[0].CodexReply},
	} {
		event["session_id"], event["turn_id"] = start.Session, "handoff-turn"
		payload, err := json.Marshal(event)
		if err != nil {
			return err
		}
		result, err := runStep(executable, step{Args: []string{"__hook", "codex"}, Input: payload})
		if err != nil {
			return err
		}
		if result["code"] != 0 || result["stderr"] != "" {
			return fmt.Errorf("Codex %s failed: %v", event["hook_event_name"], result)
		}
	}
	// Remain available until the switch stops the verified old provider.
	_, err = io.Copy(io.Discard, os.Stdin)
	return err
}

func runStep(executable string, step step) (map[string]any, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(executable, step.Args...)
	if step.SharedCodex {
		cmd.Env = append(os.Environ(), "TMT_CODEX_CHANNEL_BINDING=11111111-1111-4111-8111-111111111111", "TMT_CODEX_CHANNEL_GENERATION=1")
	}
	var input bytes.Buffer
	if len(step.Input) > 0 && string(step.Input) != "null" {
		if err := json.Compact(&input, step.Input); err != nil {
			return nil, err
		}
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = &input, &stdout, &stderr
	started := time.Now()
	err := cmd.Run()
	elapsed := float64(time.Since(started)) / float64(time.Millisecond)
	if _, err := childExit(err, cmd); err != nil {
		return nil, err
	}
	if step.WaitForFlush != nil {
		if err := waitForFlush(*step.WaitForFlush); err != nil {
			return nil, err
		}
	}
	badge, err := paneBadge()
	if err != nil {
		return nil, err
	}
	var code any
	if status := cmd.ProcessState.ExitCode(); status >= 0 {
		code = status
	}
	result := map[string]any{"code": code, "badge": badge, "stdout": stdout.String(), "stderr": stderr.String()}
	if step.Measure {
		result["elapsedMs"] = elapsed
	}
	return result, nil
}

func childExit(err error, cmd *exec.Cmd) (int, error) {
	if cmd.ProcessState == nil {
		return 1, err
	}
	if status := cmd.ProcessState.ExitCode(); status >= 0 {
		return status, nil
	}
	return 1, nil
}

func waitCheckpoint(path string) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if string(data) == "continue" {
			return nil
		}
		if !time.Now().Before(deadline) {
			return errors.New("checkpoint was not released")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func traceEvent(path string, started time.Time, event map[string]any) error {
	if path == "" {
		return nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o666)
	if err != nil {
		return err
	}
	err = json.NewEncoder(file).Encode(map[string]any{
		"atMs": time.Now().UnixMilli(), "elapsedMs": time.Since(started).Milliseconds(), "event": event,
	})
	return errors.Join(err, file.Close())
}

func receiveDelivery(input io.Reader) ([]string, error) {
	var lines []string
	reader := bufio.NewReader(input)
	for {
		line, err := reader.ReadString('\n')
		if len(line) != 0 {
			line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			lines = append(lines, line)
			if strings.HasPrefix(line, "<tmt-request ") && strings.HasSuffix(line, "</tmt-request>") {
				return lines, nil
			}
			if strings.HasPrefix(line, "Reply with the command above (add --quiet if you only confirm); chat output does not answer it.") ||
				strings.HasPrefix(line, "Answer each request with its own reply command above (add --quiet if you only confirm); chat output does not answer it.") {
				// The text ends its own line. An agent stays for the Enter after it.
				if _, err := reader.ReadString('\n'); err != nil && !errors.Is(err, io.EOF) {
					return nil, err
				}
				return lines, nil
			}
		}
		if errors.Is(err, io.EOF) {
			if lines == nil {
				lines = []string{}
			}
			return lines, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func extension(path, suffix string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + suffix
}

func writeJSONWithRename(path, temporary string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.WriteFile(temporary, data, 0o666); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

// Verify the invocation-only hook before running the fixture's explicit argv.
// Never execute shell text from a settings document.
func hasRuleHook(config map[string]any, executable, provider string) bool {
	matcher := "Bash"
	if provider == "claude" {
		matcher = "Bash|Monitor"
	}
	command := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "' __rule-hook " + provider
	hooks, _ := config["hooks"].(map[string]any)
	groups, _ := hooks["PreToolUse"].([]any)
	count := 0
	for _, raw := range groups {
		group, _ := raw.(map[string]any)
		if group["matcher"] != matcher {
			continue
		}
		handlers, _ := group["hooks"].([]any)
		for _, item := range handlers {
			h, _ := item.(map[string]any)
			if h["type"] == "command" && h["command"] == command {
				count++
			}
		}
	}
	return count == 1
}
