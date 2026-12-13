// fakeclaude drives deterministic provider callbacks in private tmux tests.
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
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	turnfixture "github.com/tmt-ninja/tmt/go/test/fixtures/turn"
)

const session = "55555555-5555-4555-8555-555555555555"

// clearedSession is the conversation a /clear or resume-other starts.
const clearedSession = "66666666-6666-4666-8666-666666666666"

func main() {
	if dir := os.Getenv("TMT_TEST_TURN_DIR"); dir != "" {
		if err := turnfixture.Run(dir, os.Getenv("TMT_EXECUTABLE")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	binary, fixture := os.Getenv("TMT_EXECUTABLE"), os.Getenv("TMT_FAKE_CLAUDE")
	if !filepath.IsAbs(binary) || filepath.Base(binary) != flavor.Binary ||
		!filepath.IsAbs(fixture) || !filepath.IsAbs(os.Getenv(flavor.EnvHome)) ||
		!filepath.IsAbs(os.Getenv("CLAUDE_CONFIG_DIR")) {
		return errors.New("Claude callback fixture requires a pinned test executable and private roots")
	}
	launch := digestLaunch(os.Args[1:], binary)
	// Opt in with TMT_FAKE_CLAUDE_WRAPPED when an exec wrapper launches this
	// fake: such a launch has no Digest hooks, so the Digest steps are unused.
	if launch == "" && os.Getenv("TMT_FAKE_CLAUDE_WRAPPED") == "" {
		return errors.New("missing exact Digest launch argument")
	}
	// Opt in with TMT_FAKE_CLAUDE_HOOK_EXECUTABLE to run the hooks through
	// another runtime: only the pinned native oracle or a binary beside this
	// fake in the test's private directory, never one resolved from PATH.
	if hook := os.Getenv("TMT_FAKE_CLAUDE_HOOK_EXECUTABLE"); hook != "" {
		self, err := os.Executable()
		if err != nil || !filepath.IsAbs(hook) || filepath.Base(hook) != flavor.Binary ||
			hook != os.Getenv("TMT_GO_PARITY_NATIVE") && filepath.Dir(hook) != filepath.Dir(self) {
			return errors.New("hook executable must be the native oracle or a private test binary")
		}
		binary = hook
	}
	// The launch argv, NUL-separated, so a test can read the resumed session
	// and any initial handoff message.
	if err := report(fixture, "argv", []byte(strings.Join(os.Args[1:], "\x00"))); err != nil {
		return err
	}
	if other := os.Getenv("TMT_FAKE_CLAUDE_SESSION"); other != "" {
		// The override is reported so a test can prove it reached the fake.
		if err := report(fixture, "session", []byte(other)); err != nil {
			return err
		}
	}
	if marker := os.Getenv("PROVIDER_FIXTURE_ONLY"); marker != "" {
		if err := report(fixture, "provider-env", []byte(marker)); err != nil {
			return err
		}
	}
	if err := report(fixture, "ready", []byte(fmt.Sprintf("%d %d", os.Getpid(), os.Getppid()))); err != nil {
		return err
	}
	if os.Getenv("TMT_FAKE_CLAUDE_REPLY") != "" {
		// The reply mode draws a screen: a real idle Claude's input prompt by
		// default, or (TMT_FAKE_CLAUDE_SCREEN) nothing or an approval prompt.
		switch os.Getenv("TMT_FAKE_CLAUDE_SCREEN") {
		case "blank":
		case "approval":
			fmt.Print("\nDo you want to proceed?\n❯ 1. Yes\n  2. No\n")
		default:
			fmt.Print("\n❯\n")
		}
	}
	steps := bufio.NewScanner(os.Stdin)
	for steps.Scan() {
		switch step := steps.Text(); step {
		case "startup":
			start := map[string]any{"hook_event_name": "SessionStart", "source": "startup"}
			// Opt in with TMT_FAKE_CLAUDE_MODEL to report the model Claude
			// started with, as a real SessionStart does.
			if model := os.Getenv("TMT_FAKE_CLAUDE_MODEL"); model != "" {
				start["model"] = model
			}
			out, err := invoke(binary, []string{"__hook", "claude"}, start)
			if err != nil {
				return err
			}
			if err := report(fixture, step, out); err != nil {
				return err
			}
		case "startup-debug-denied", "startup-quiet-denied", "startup-debug-refused", "startup-quiet-refused", "startup-debug-success":
			debug := "1"
			if step == "startup-quiet-denied" || step == "startup-quiet-refused" {
				debug = "0"
			}
			if err := startupDiagnostic(binary, fixture, step, debug); err != nil {
				return err
			}
		case "context-prompt", "context-foreign", "context-ended", "context-after-end":
			event, key := "UserPromptSubmit", session
			switch step {
			case "context-foreign":
				key = clearedSession
			case "context-ended":
				event = "SessionEnd"
			}
			payload := map[string]any{"hook_event_name": event, "session_id": key, "reason": "other"}
			if step != "context-after-end" {
				payload["prompt"] = "private prompt"
			}
			status, output := probe(binary, payload)
			if status != 0 {
				return fmt.Errorf("context fixture hook exited %d: %s", status, output)
			}
			if err := report(fixture, step, []byte(output)); err != nil {
				return err
			}
		case "notice-current", "notice-legacy", "notice-repeat":
			command := "__focus-hook"
			if step == "notice-current" {
				command = "__digest-hook"
			}
			out, err := invoke(binary, []string{command, "claude", "--launch", launch}, map[string]any{
				"hook_event_name": "Stop", "stop_hook_active": false,
			})
			if err != nil {
				return err
			}
			if err := report(fixture, step, out); err != nil {
				return err
			}
		case "manual-rebind":
			// Keep the provider and inherited launch coordinates alive across
			// both public commands, like a command run from Claude itself.
			for _, args := range [][]string{{"unbind", "--json"}, {"name", "Worker", "--json"}} {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				cmd := exec.CommandContext(ctx, binary, args...)
				cmd.Env = append(os.Environ(), "CLAUDE_PID="+strconv.Itoa(os.Getpid()), "CLAUDE_CODE_SESSION_ID="+session)
				out, err := cmd.CombinedOutput()
				cancel()
				if err != nil {
					return report(fixture, step, fmt.Appendf(nil, "%s: %v %s", args[0], err, out))
				}
			}
			if err := report(fixture, step, []byte("bound")); err != nil {
				return err
			}
		case "rebound-stop":
			out, err := invoke(binary, []string{"__hook", "claude"}, map[string]any{"hook_event_name": "Stop", "stop_hook_active": false, "last_assistant_message": "after rebind"})
			if err != nil {
				return err
			}
			if err := report(fixture, step, out); err != nil {
				return err
			}
		case "digest", "continued":
			if err := turn(binary, fixture, launch, step); err != nil {
				return err
			}
		case "clear", "resume-other":
			// clear: /clear, the current conversation's end, then the next
			// one's start. resume-other: a resume of another conversation
			// that arrives before any end. Each callback's exit status and
			// output are reported, since a runtime may fail either one.
			callbacks := []map[string]any{
				{"hook_event_name": "SessionEnd", "reason": "clear", "session_id": session},
				{"hook_event_name": "SessionStart", "source": "clear", "session_id": clearedSession},
			}
			if step == "resume-other" {
				callbacks = []map[string]any{{"hook_event_name": "SessionStart", "source": "resume", "session_id": clearedSession}}
			}
			var outcome strings.Builder
			for _, callback := range callbacks {
				status, out := probe(binary, callback)
				fmt.Fprintf(&outcome, "%s status=%d output=%q\n", callback["hook_event_name"], status, out)
			}
			if err := report(fixture, step, []byte(outcome.String())); err != nil {
				return err
			}
		case "exit":
			return nil
		default:
			// "payload <name>" sends, byte for byte, the hook payload a test wrote to
			// <name>.json in the fixture directory and reports the
			// callback's exit status and output under <name>.
			if name, ok := strings.CutPrefix(step, "payload "); ok {
				if name == "" || name == "." || name == ".." || name != filepath.Base(name) {
					return fmt.Errorf("payload step needs a plain name: %q", step)
				}
				data, err := os.ReadFile(filepath.Join(fixture, name+".json"))
				if err != nil {
					return err
				}
				// The hook reads the file's own bytes: member order, number
				// forms and repeated members reach it as the test wrote them.
				if !json.Valid(data) {
					return fmt.Errorf("payload %s is not JSON", name)
				}
				status, out := probeBytes(binary, data)
				if err := report(fixture, name, fmt.Appendf(nil, "status=%d output=%q", status, out)); err != nil {
					return err
				}
				continue
			}
			// Opt in with TMT_FAKE_CLAUDE_REPLY: a pasted request's
			// receipt-bound reply command is answered once, through the
			// pinned runtime under test, and the request is reported.
			if os.Getenv("TMT_FAKE_CLAUDE_REPLY") == "" {
				continue
			}
			request, receipt := pastedReply(step)
			if request == "" {
				continue
			}
			if os.Getenv("TMT_FAKE_CLAUDE_REPLY") == "hold" {
				// The test changes state while the request waits, then
				// releases the reply.
				if err := report(fixture, "request", []byte(request)); err != nil {
					return err
				}
				for _, err := os.Stat(filepath.Join(fixture, "go-reply")); err != nil; _, err = os.Stat(filepath.Join(fixture, "go-reply")) {
					time.Sleep(20 * time.Millisecond)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			out, err := exec.CommandContext(ctx, binary, "reply", request, "--receipt", receipt, "--message", "notes saved").CombinedOutput()
			cancel()
			if err != nil {
				return fmt.Errorf("reply failed: %w: %s", err, out)
			}
			if err := report(fixture, "replied", []byte(request)); err != nil {
				return err
			}
		}
	}
	return steps.Err()
}

func digestLaunch(args []string, executable string) string {
	quoted := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "'"
	prefix := quoted + " __digest-hook claude --launch '"
	for i, arg := range args {
		if arg != "--settings" || i+1 >= len(args) {
			continue
		}
		var settings struct {
			Hooks map[string][]struct{ Hooks []struct{ Command string } }
		}
		if json.Unmarshal([]byte(args[i+1]), &settings) != nil {
			return ""
		}
		var launch string
		for _, group := range settings.Hooks["Stop"] {
			for _, hook := range group.Hooks {
				raw, has := strings.CutPrefix(hook.Command, prefix)
				if !has {
					continue
				}
				raw, complete := strings.CutSuffix(raw, "'")
				raw = strings.ReplaceAll(raw, "'\\''", "'")
				if launch != "" || !complete || !json.Valid([]byte(raw)) {
					return ""
				}
				launch = raw
			}
		}
		return launch
	}
	return ""
}

func turn(binary, fixture, launch, step string) error {
	active := step == "continued"
	answer := "after digest"
	if !active {
		answer = "before digest"
		if _, err := invoke(binary, []string{"__hook", "claude"}, map[string]any{"hook_event_name": "UserPromptSubmit"}); err != nil {
			return err
		}
	}
	body := map[string]any{"hook_event_name": "Stop", "stop_hook_active": active, "last_assistant_message": answer}
	if _, err := invoke(binary, []string{"__hook", "claude"}, body); err != nil {
		return err
	}
	out, err := invoke(binary, []string{"__digest-hook", "claude", "--launch", launch}, body)
	if err != nil {
		return err
	}
	return report(fixture, step, out)
}

func invoke(binary string, args []string, body map[string]any) ([]byte, error) {
	body["session_id"] = session
	// Opt in with TMT_FAKE_CLAUDE_SESSION to report another session id.
	if other := os.Getenv("TMT_FAKE_CLAUDE_SESSION"); other != "" {
		body["session_id"] = other
	}
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), "CLAUDE_PID="+strconv.Itoa(os.Getpid()))
	cmd.Stdin = strings.NewReader(string(data))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("callback failed: %w: %s", err, out)
	}
	return out, nil
}

// probe runs one `__hook claude` callback with an exact body and returns its
// exit status and combined output instead of failing the fixture.
func probe(binary string, body map[string]any) (int, string) {
	data, err := json.Marshal(body)
	if err != nil {
		return -1, err.Error()
	}
	return probeBytes(binary, data)
}

// probeBytes is probe for a body already encoded.
func probeBytes(binary string, data []byte) (int, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "__hook", "claude")
	cmd.Env = append(os.Environ(), "CLAUDE_PID="+strconv.Itoa(os.Getpid()))
	cmd.Stdin = strings.NewReader(string(data))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, string(out)
	case errors.As(err, &exit):
		return exit.ExitCode(), string(out)
	default:
		return -1, err.Error()
	}
}

func report(fixture, name string, data []byte) error {
	path := filepath.Join(fixture, name)
	if err := os.WriteFile(path+".temporary", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".temporary", path)
}

func startupDiagnostic(binary, fixture, step, debug string) error {
	body, err := json.Marshal(map[string]string{
		"hook_event_name": "SessionStart", "source": "startup", "session_id": session, "model": "after-model",
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "__hook", "claude")
	cmd.Env = append(os.Environ(), "CLAUDE_PID="+strconv.Itoa(os.Getpid()), "TMT_HOOK_DEBUG="+debug)
	cmd.Stdin = strings.NewReader(string(body))
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	var status int
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return err
		}
		status = exit.ExitCode()
	}
	data, err := json.Marshal(struct {
		Status         int
		Stdout, Stderr string
	}{status, stdout.String(), stderr.String()})
	if err != nil {
		return err
	}
	return report(fixture, step, data)
}

// pastedReply finds "<binary> reply <request> --receipt <receipt>" in a
// pasted line.
func pastedReply(line string) (request, receipt string) {
	words := strings.Fields(line)
	for i := 0; i+3 < len(words); i++ {
		if words[i] == "reply" && strings.HasPrefix(words[i+1], "req_") && words[i+2] == "--receipt" {
			return strings.Trim(words[i+1], "`'\""), strings.Trim(words[i+3], "`'\"")
		}
	}
	return "", ""
}
