package main

import (
	"bufio"
	"context"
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
	if err := checkFakeLifecycleRegistration(os.Args[1:], executable); err != nil {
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
	if err := os.WriteFile(filepath.Join(dir, "provider-ready"), nil, 0600); err != nil {
		return err
	}
	input := bufio.NewScanner(os.Stdin)
	for input.Scan() {
		stage := input.Text()
		if stage == "quit" {
			return nil
		}
		payload, ok := payloads[stage]
		if !ok {
			return fmt.Errorf("unknown fake Codex callback stage %q", stage)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		command := exec.CommandContext(ctx, executable, "__hook", "codex")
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

func checkFakeLifecycleRegistration(args []string, executable string) error {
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
		if toml.Unmarshal([]byte(args[i+1]), &settings) != nil || len(settings.Hooks) != 2 {
			return errors.New("fake Codex did not receive the exact lifecycle hook events")
		}
		want := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "' __hook codex"
		for _, event := range []string{"SessionStart", "SessionEnd"} {
			group := settings.Hooks[event]
			if len(group) != 1 || len(group[0].Hooks) != 1 ||
				group[0].Hooks[0] != (handler{Command: want, Type: "command", Timeout: 3}) {
				return fmt.Errorf("fake Codex received invalid %s registration", event)
			}
		}
		return nil
	}
	return errors.New("fake Codex did not receive a lifecycle hook override")
}

func runSharedHookFixture(dir, executable string) {
	if !privateReplyExecutable(executable) || os.Getenv("TMT_CODEX_CHANNEL_BINDING") == "" ||
		os.Getenv("TMT_CODEX_CHANNEL_GENERATION") == "" {
		_ = os.WriteFile(filepath.Join(dir, "shared-hook-error"), []byte("missing scoped fixture environment"), 0600)
		return
	}
	for _, stage := range []struct{ name, payload string }{
		{"clear", `{"hook_event_name":"SessionStart","source":"clear","session_id":"` + threadID + `"}`},
		{"fork", `{"hook_event_name":"SessionStart","source":"fork","session_id":"` + threadID + `"}`},
		{"end", `{"hook_event_name":"SessionEnd","session_id":"` + threadID + `"}`},
		{"restart", `{"hook_event_name":"SessionStart","source":"startup","session_id":"` + threadID + `"}`},
	} {
		if _, err := waitFile(filepath.Join(dir, "shared-hook-"+stage.name)); err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		command := exec.CommandContext(ctx, executable, "__hook", "codex")
		command.Stdin = strings.NewReader(stage.payload)
		output, err := command.CombinedOutput()
		cancel()
		if err != nil {
			_ = os.WriteFile(filepath.Join(dir, "shared-hook-error"), []byte(err.Error()), 0600)
			return
		}
		path := filepath.Join(dir, "shared-result-"+stage.name)
		if os.WriteFile(path+".tmp", output, 0600) != nil || os.Rename(path+".tmp", path) != nil {
			return
		}
	}
}
