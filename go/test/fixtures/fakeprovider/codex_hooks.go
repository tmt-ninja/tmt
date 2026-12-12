package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func runCodexHookFixture(dir, executable string) error {
	if !privateReplyExecutable(executable) || !filepath.IsAbs(dir) {
		return errors.New("fake Codex hooks require a private fixture and explicit launcher")
	}
	if err := checkFakeObserverRegistration(os.Args[1:], executable); err != nil {
		return err
	}
	const first = "60000000-0000-4000-8000-000000000001"
	const second = "60000000-0000-4000-8000-000000000002"
	payloads := map[string]string{
		"start":         `{"hook_event_name":"SessionStart","source":"startup","session_id":"` + first + `"}`,
		"end":           `{"hook_event_name":"SessionEnd","session_id":"` + first + `"}`,
		"resume":        `{"hook_event_name":"SessionStart","source":"resume","session_id":"` + second + `"}`,
		"stale-end":     `{"hook_event_name":"SessionEnd","session_id":"` + first + `"}`,
		"resume-end":    `{"hook_event_name":"SessionEnd","session_id":"` + second + `"}`,
		"compact":       `{"hook_event_name":"SessionStart","source":"compact","session_id":"` + second + `"}`,
		"stale-compact": `{"hook_event_name":"SessionStart","source":"compact","session_id":"` + first + `"}`,
		"clear":         `{"hook_event_name":"SessionStart","source":"clear","session_id":"` + first + `"}`,
		"clear-end":     `{"hook_event_name":"SessionEnd","session_id":"` + first + `"}`,
		"stale-fork":    `{"hook_event_name":"SessionStart","source":"fork","session_id":"` + second + `"}`,
		"fork":          `{"hook_event_name":"SessionStart","source":"fork","session_id":"` + second + `"}`,
	}
	ready := filepath.Join(dir, "provider-ready")
	if err := os.WriteFile(ready+".tmp", []byte(fmt.Sprintf("%d %d", os.Getpid(), os.Getppid())), 0600); err != nil {
		return err
	}
	if err := os.Rename(ready+".tmp", ready); err != nil {
		return err
	}
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		stage := input.Text()
		if stage == "quit" {
			return nil
		}
		// "worker:<stage>" runs that stage's callback as `__hook codex
		// --worker` and reports its exit status and stdout, failed or not.
		report := stage
		stage, worker := strings.CutPrefix(stage, "worker:")
		// An activity stage runs on the second thread unless it names one:
		// "<stage>@1" or "<stage>@2". Any other suffix is refused.
		name, thread := stage, second
		if base, suffix, found := strings.Cut(stage, "@"); found {
			switch suffix {
			case "1":
				thread = first
			case "2":
			default:
				return fmt.Errorf("unknown fake Codex thread in stage %q", stage)
			}
			name = base
		}
		payload := ""
		if name == stage {
			payload = payloads[stage]
		}
		// "payload <name>" sends the bytes of <dir>/<name>.json, which must
		// be JSON, to `__hook codex` unchanged and reports under <name>: a
		// test's own callback, for members the fixed stages do not carry.
		if file, custom := strings.CutPrefix(stage, "payload "); custom && !worker {
			if file == "" || strings.ContainsAny(file, "/\\.") {
				return fmt.Errorf("unsafe fake Codex payload name %q", file)
			}
			body, err := os.ReadFile(filepath.Join(dir, file+".json"))
			if err != nil || !json.Valid(body) {
				return fmt.Errorf("fake Codex payload %q is not a JSON file: %v", file, err)
			}
			payload, name, report = string(body), "payload", file
		}
		if payload == "" {
			payload = codexActivityFixturePayload(name, thread)
		}
		if payload == "" {
			return fmt.Errorf("unknown fake Codex callback stage %q", stage)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		args := fakeCodexHookArgs(name)
		if worker {
			args = []string{"__hook", "codex", "--worker"}
		}
		command := exec.CommandContext(ctx, executable, args...)
		command.Stdin = strings.NewReader(payload)
		var output []byte
		var err error
		if worker {
			output, err = command.Output()
			var exit *exec.ExitError
			status := 0
			if errors.As(err, &exit) {
				status, err = exit.ExitCode(), nil
			}
			output = append([]byte(fmt.Sprintf("status=%d\n", status)), output...)
		} else {
			output, err = command.CombinedOutput()
		}
		cancel()
		if err != nil {
			return fmt.Errorf("fake Codex callback failed: %w", err)
		}
		// Write the result atomically so the test only observes a settled hook.
		path := filepath.Join(dir, strings.ReplaceAll(report, ":", "-"))
		if err := os.WriteFile(path+".tmp", output, 0600); err != nil {
			return err
		}
		if err := os.Rename(path+".tmp", path); err != nil {
			return err
		}
	}
	return input.Err()
}

func checkFakeObserverRegistration(args []string, executable string) error {
	for i, option := range args {
		if option != "-c" || i+1 == len(args) || !strings.HasPrefix(args[i+1], "hooks=") {
			continue
		}
		type handler struct {
			Command string `toml:"command"`
			Type    string `toml:"type"`
			Timeout int    `toml:"timeout"`
		}
		var settings struct {
			Hooks map[string][]struct {
				Hooks []handler `toml:"hooks"`
			} `toml:"hooks"`
		}
		if toml.Unmarshal([]byte(args[i+1]), &settings) != nil || len(settings.Hooks) != 5 {
			return errors.New("fake Codex did not receive the exact observer events")
		}
		want := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "' __hook codex"
		for _, event := range []string{"SessionStart", "SessionEnd", "UserPromptSubmit", "Stop", "Interrupt"} {
			command := want
			if event == "Stop" {
				command = strings.TrimSuffix(want, " __hook codex") + " __digest-hook codex --discover-launch"
			}
			group := settings.Hooks[event]
			if len(group) != 1 || len(group[0].Hooks) != 1 ||
				group[0].Hooks[0] != (handler{Command: command, Type: "command", Timeout: 3}) {
				return fmt.Errorf("fake Codex received invalid %s registration", event)
			}
		}
		return nil
	}
	return errors.New("fake Codex did not receive an observer override")
}

func runSharedHookFixture(dir, executable string) {
	if !privateReplyExecutable(executable) || os.Getenv("TMT_CODEX_CHANNEL_BINDING") == "" ||
		os.Getenv("TMT_CODEX_CHANNEL_GENERATION") == "" {
		_ = os.WriteFile(filepath.Join(dir, "shared-hook-error"), []byte("missing scoped fixture environment"), 0600)
		return
	}
	if err := checkFakeObserverRegistration(os.Args[1:], executable); err != nil {
		_ = os.WriteFile(filepath.Join(dir, "shared-hook-error"), []byte(err.Error()), 0600)
		return
	}
	lifecycle := map[string]string{
		"clear":   `{"hook_event_name":"SessionStart","source":"clear","session_id":"` + threadID + `"}`,
		"fork":    `{"hook_event_name":"SessionStart","source":"fork","session_id":"` + threadID + `"}`,
		"end":     `{"hook_event_name":"SessionEnd","session_id":"` + threadID + `"}`,
		"restart": `{"hook_event_name":"SessionStart","source":"startup","session_id":"` + threadID + `"}`,
	}
	for _, stage := range []string{"clear", "turn-start", "stale-stop", "turn-stop", "continue-stop", "next-turn",
		"subagent-interrupt", "main-interrupt", "digest-prompt", "digest-offer", "digest-ignored", "confirm-digest", "fork", "end", "restart"} {
		if _, err := waitFile(filepath.Join(dir, "shared-hook-"+stage)); err != nil {
			return
		}
		payload := lifecycle[stage]
		if payload == "" {
			payload = codexActivityFixturePayload(stage, threadID)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		command := exec.CommandContext(ctx, executable, fakeCodexHookArgs(stage)...)
		command.Stdin = strings.NewReader(payload)
		output, err := command.CombinedOutput()
		cancel()
		if err != nil {
			_ = os.WriteFile(filepath.Join(dir, "shared-hook-error"), []byte(err.Error()), 0600)
			return
		}
		path := filepath.Join(dir, "shared-result-"+stage)
		if os.WriteFile(path+".tmp", output, 0600) != nil || os.Rename(path+".tmp", path) != nil {
			return
		}
	}
}

func codexActivityFixturePayload(stage, session string) string {
	switch stage {
	case "turn-start":
		return `{"hook_event_name":"UserPromptSubmit","session_id":"` + session + `","turn_id":"turn-one","model":"observed-fixture","prompt":"private ignored prompt"}`
	case "stale-stop":
		return `{"hook_event_name":"Stop","session_id":"` + session + `","turn_id":"stale-turn","stop_hook_active":false,"last_assistant_message":"wrong turn final"}`
	case "turn-stop":
		return `{"hook_event_name":"Stop","session_id":"` + session + `","turn_id":"turn-one","stop_hook_active":false,"last_assistant_message":"exact private Codex final"}`
	case "continue-stop":
		return `{"hook_event_name":"Stop","session_id":"` + session + `","turn_id":"turn-one","stop_hook_active":true,"last_assistant_message":"continued private Codex final"}`
	case "digest-prompt":
		return `{"hook_event_name":"UserPromptSubmit","session_id":"` + session + `","turn_id":"digest-turn"}`
	case "digest-offer":
		return `{"hook_event_name":"Stop","session_id":"` + session + `","turn_id":"digest-turn","stop_hook_active":false,"last_assistant_message":"before Codex digest"}`
	case "digest-ignored", "confirm-digest":
		return `{"hook_event_name":"Stop","session_id":"` + session + `","turn_id":"digest-turn","stop_hook_active":true,"last_assistant_message":"after Codex digest"}`
	case "next-turn":
		return `{"hook_event_name":"UserPromptSubmit","session_id":"` + session + `","turn_id":"turn-two"}`
	case "subagent-interrupt":
		return `{"hook_event_name":"Interrupt","session_id":"` + session + `","turn_id":"turn-two","agent_id":"other"}`
	case "main-interrupt":
		return `{"hook_event_name":"Interrupt","session_id":"` + session + `","turn_id":"turn-two","last_assistant_message":"not a final"}`
	default:
		return ""
	}
}

func fakeCodexHookArgs(stage string) []string {
	if stage == "digest-offer" || stage == "digest-ignored" {
		return []string{"__digest-hook", "codex", "--discover-launch"}
	}
	return []string{"__hook", "codex"}
}
