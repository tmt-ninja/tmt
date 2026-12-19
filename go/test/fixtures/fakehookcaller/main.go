// fakehookcaller is a provider started by hand in a private tmux pane, outside
// any tmt launch: built under the provider's name, it sends each payload file
// event-1, event-2, ... through `__hook <its own name>` as its child, so the
// hook observes a provider caller. It records stdout and stderr separately.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	dir, launcher := os.Getenv("TMT_HOOK_CALLER_DIR"), os.Getenv("TMT_EXECUTABLE")
	provider := filepath.Base(os.Args[0])
	if !filepath.IsAbs(dir) || !filepath.IsAbs(launcher) || !slices.Contains([]string{"tmt", "tmt-go"}, filepath.Base(launcher)) ||
		!slices.Contains([]string{"claude", "codex", "pi"}, provider) {
		return errors.New("hook caller fixture requires a private directory, an exact launcher and a provider name")
	}
	if err := publish(dir, "ready", []byte(fmt.Sprint(os.Getpid()))); err != nil {
		return err
	}
	// TMT_HOOK_CALLER_NESTED names a second private directory: this provider
	// starts another of itself there as its own child, a provider started
	// inside another provider, and waits for it before it exits.
	if inner := os.Getenv("TMT_HOOK_CALLER_NESTED"); inner != "" {
		self, err := os.Executable()
		if err != nil || !filepath.IsAbs(inner) {
			return errors.New("a nested hook caller requires a private directory")
		}
		nested := exec.Command(self)
		nested.Env = []string{"TMT_HOOK_CALLER_DIR=" + inner}
		for _, kv := range os.Environ() {
			if key, _, _ := strings.Cut(kv, "="); key != "TMT_HOOK_CALLER_NESTED" && key != "TMT_HOOK_CALLER_DIR" {
				nested.Env = append(nested.Env, kv)
			}
		}
		if err := nested.Start(); err != nil {
			return err
		}
		defer func() { _ = nested.Wait() }()
	}
	// A private tmux server can carry its starter's provider variables. A
	// hand-started provider has no launch scope and only its own session
	// markers; Claude names itself in CLAUDE_PID.
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if key == "TMT_LAUNCH_OBSERVATION" || key == "TMT_GO_HOOK_LAUNCH" || strings.HasPrefix(key, "CLAUDE") ||
			strings.HasPrefix(key, "CODEX_") || strings.HasPrefix(key, "PI_") {
			continue
		}
		env = append(env, kv)
	}
	// TMT_HOOK_CALLER_BARE is the native claude-hook-fixture's parent: it
	// adds no provider variable of its own.
	if provider == "claude" && os.Getenv("TMT_HOOK_CALLER_BARE") != "1" {
		env = append(env, "CLAUDE_PID="+fmt.Sprint(os.Getpid()))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for i := 1; ; i++ {
		name := fmt.Sprintf("event-%d", i)
		var payload []byte
		for {
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				return nil
			}
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err == nil {
				payload = data
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * time.Millisecond):
			}
		}
		var stdout, stderr bytes.Buffer
		// event-N.cmd, published before event-N, names another CLI command
		// (one argument a line) for this step, as the native fixture's steps.
		args := []string{"__hook", provider}
		if command, err := os.ReadFile(filepath.Join(dir, name+".cmd")); err == nil {
			args = strings.Split(strings.TrimSuffix(string(command), "\n"), "\n")
		}
		// event-N.env adds this step's own variables (KEY=VALUE a line).
		stepEnv := env
		if extra, err := os.ReadFile(filepath.Join(dir, name+".env")); err == nil {
			stepEnv = append(slices.Clone(env), strings.Fields(string(extra))...)
		}
		cmd := exec.CommandContext(ctx, launcher, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr, cmd.Env = bytes.NewReader(payload), &stdout, &stderr, stepEnv
		started := time.Now()
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(&stderr, "\nexit: %v", err)
		}
		// Distinguish time spent running from time blocked or descheduled.
		elapsed := time.Since(started).String()
		if state := cmd.ProcessState; state != nil {
			elapsed += fmt.Sprintf(" user=%s sys=%s", state.UserTime(), state.SystemTime())
		}
		if err := publish(dir, name+".elapsed", []byte(elapsed)); err != nil {
			return err
		}
		if err := publish(dir, name+".out", stdout.Bytes()); err != nil {
			return err
		}
		if err := publish(dir, name+".err", stderr.Bytes()); err != nil {
			return err
		}
		if err := publish(dir, name+".done", nil); err != nil {
			return err
		}
	}
}

func publish(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}
