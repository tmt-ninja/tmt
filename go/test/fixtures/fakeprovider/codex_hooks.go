package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func runCodexHookFixture(dir, executable string) error {
	if !privateReplyExecutable(executable) || !filepath.IsAbs(dir) {
		return errors.New("fake Codex hooks require a private fixture and explicit launcher")
	}
	registration := checkFakeObserverRegistration(os.Args[1:], executable)
	writeLaunchProbe(dir, executable, registration)
	if registration != nil {
		return registration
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
	if err := os.WriteFile(filepath.Join(dir, "provider-ready"), nil, 0600); err != nil {
		return err
	}
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		stage := input.Text()
		if stage == "quit" {
			return nil
		}
		payload := payloads[stage]
		if payload == "" {
			payload = codexActivityFixturePayload(stage, second)
		}
		if payload == "" {
			return fmt.Errorf("unknown fake Codex callback stage %q", stage)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		command := exec.CommandContext(ctx, executable, fakeCodexHookArgs(stage)...)
		command.Stdin = strings.NewReader(payload)
		output, err := command.CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("fake Codex callback failed: %w", err)
		}
		// Write the result atomically so the test only observes a settled hook.
		path := filepath.Join(dir, stage)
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

// writeLaunchProbe records, inside the private fixture world only, the argv
// the launcher passed and the names (never the values) of the environment,
// so a paired test can compare how each runtime starts the provider.
func writeLaunchProbe(dir, executable string, registration error) {
	var b strings.Builder
	b.WriteString("argv:")
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, "hooks=") {
			arg = "hooks=" + strings.ReplaceAll(strings.TrimPrefix(arg, "hooks="), executable, "<launcher>")
		}
		b.WriteString(" " + strconv.Quote(arg))
	}
	names := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		names = append(names, name)
	}
	slices.Sort(names)
	b.WriteString("\nenv: " + strings.Join(names, " "))
	b.WriteString("\nregistration: " + fmt.Sprint(registration) + "\n")
	_ = os.WriteFile(filepath.Join(dir, "launch-probe"), []byte(b.String()), 0600)
}
