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
)

func runCodexHookFixture(dir, executable string) error {
	if !privateReplyExecutable(executable) || !filepath.IsAbs(dir) {
		return errors.New("fake Codex hooks require a private fixture and explicit launcher")
	}
	const first = "60000000-0000-4000-8000-000000000001"
	const second = "60000000-0000-4000-8000-000000000002"
	payloads := map[string]string{
		"start":      `{"hook_event_name":"SessionStart","source":"startup","session_id":"` + first + `"}`,
		"end":        `{"hook_event_name":"SessionEnd","session_id":"` + first + `"}`,
		"resume":     `{"hook_event_name":"SessionStart","source":"resume","session_id":"` + second + `"}`,
		"stale-end":  `{"hook_event_name":"SessionEnd","session_id":"` + first + `"}`,
		"resume-end": `{"hook_event_name":"SessionEnd","session_id":"` + second + `"}`,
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
