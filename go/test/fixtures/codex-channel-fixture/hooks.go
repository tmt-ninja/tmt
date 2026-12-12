package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/test/fixtures/internal/hookfixture"
)

type commandDescriptor struct {
	Executable string
	Args       []string
}

func hook(session, source, model string) error {
	return runHook(session, "hook", object{"hook_event_name": "SessionStart", "source": source, "session_id": session, "model": model})
}

func activity(session string) error {
	turn := newID()
	if err := runHook(session, "prompt-hook", object{
		"hook_event_name": "UserPromptSubmit", "session_id": session, "turn_id": turn, "prompt": "fixture turn",
	}); err != nil {
		return err
	}
	finish := os.Getenv("MOCK_CHANNEL_LOG") + ".finish-turn"
	deadline := time.Now().Add(15 * time.Second)
	for {
		if _, err := os.Stat(finish); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if !time.Now().Before(deadline) {
			return errors.New("activity assertion did not release fixture turn")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return runHook(session, "stop-hook", object{
		"hook_event_name": "Stop", "session_id": session, "turn_id": turn, "transcript_path": nil,
	})
}

func peerCommand(args ...string) (*exec.Cmd, error) {
	var peer commandDescriptor
	if err := json.Unmarshal([]byte(os.Getenv("MOCK_PEER")), &peer); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(peer.Executable) {
		return nil, errors.New("fixture peer executable must be an absolute path")
	}
	return exec.Command(peer.Executable, append(peer.Args, args...)...), nil
}

func capture(cmd *exec.Cmd, input []byte) (stdout, stderr string, err error) {
	var out, diagnostics bytes.Buffer
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stdout, cmd.Stderr = &out, &diagnostics
	err = cmd.Run()
	return strings.ToValidUTF8(out.String(), "\uFFFD"), strings.ToValidUTF8(diagnostics.String(), "\uFFFD"), err
}

func runHook(session, name string, payload object) error {
	cmd, err := peerCommand("__hook", "codex")
	if err != nil {
		return err
	}
	input, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	started := time.Now()
	record(object{"event": "hook-arrived", "thread": session})
	stdout, stderr, result := capture(cmd, input)
	if cmd.ProcessState == nil {
		return result
	}
	if name == "stop-hook" {
		record(object{"event": "stop-queued", "thread": session, "ok": result == nil})
		if err := waitForFlush(); err != nil {
			return err
		}
	}
	record(object{"event": name, "thread": session, "elapsedMs": time.Since(started).Milliseconds(),
		"ok": result == nil, "stdout": stdout, "stderr": stderr})
	return nil
}

func waitForFlush() error {
	event("stop-waiting")
	var wait struct{ Node, Script, Directory string }
	if err := json.Unmarshal([]byte(os.Getenv("MOCK_HOOK_FLUSH_WAIT")), &wait); err != nil {
		return err
	}
	stderr, err := hookfixture.Flush(wait.Node, wait.Script, wait.Directory)
	if err != nil {
		return fmt.Errorf("queued Stop acknowledgment failed: %s", stderr)
	}
	return nil
}

func autoreply(content string) error {
	words := strings.Fields(content)
	for i := 0; i+1 < len(words); i++ {
		if words[i] != "tmt" || words[i+1] != "reply" {
			continue
		}
		if i+4 >= len(words) || words[i+3] != "--receipt" {
			return errors.New("fixture reply command is missing its receipt")
		}
		cmd, err := peerCommand("reply", words[i+2], "--receipt", words[i+4], "--message", "channel-ok", "--json")
		if err != nil {
			return err
		}
		stdout, stderr, result := capture(cmd, nil)
		if cmd.ProcessState == nil {
			return result
		}
		record(object{"event": "reply", "ok": result == nil, "stdout": stdout, "stderr": stderr})
		break
	}
	return nil
}

type hookGroup struct {
	Hooks []hookHandler `json:"hooks"`
}

type hookHandler struct {
	Command string `json:"command"`
}

func digestDefinitions(args []string) (map[string][]hookGroup, error) {
	home := os.Getenv("CODEX_HOME")
	if !filepath.IsAbs(home) {
		return nil, errors.New("digest fixture requires a private CODEX_HOME")
	}
	definitions := make(map[string][]hookGroup)
	user, err := os.ReadFile(filepath.Join(home, "hooks.json"))
	if err == nil {
		var config struct{ Hooks map[string][]hookGroup }
		if err := json.Unmarshal(user, &config); err != nil {
			return nil, err
		}
		if config.Hooks == nil {
			return nil, errors.New("invalid user hooks")
		}
		definitions = config.Hooks
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	overrides := make(map[string][]hookGroup)
	for i, arg := range args {
		if (arg != "-c" && arg != "--config") || i+1 >= len(args) {
			continue
		}
		var config struct{ Hooks map[string][]hookGroup }
		if err := toml.Unmarshal([]byte(args[i+1]), &config); err != nil {
			return nil, err
		}
		for name, groups := range config.Hooks {
			overrides[name] = groups
		}
	}
	for name, groups := range overrides {
		definitions[name] = append(definitions[name], groups...)
	}
	return definitions, nil
}

func digestSteps(args []string, session func() string) {
	if err := runDigestSteps(args, session); err != nil {
		panic(err)
	}
}

func runDigestSteps(args []string, session func() string) error {
	if os.Getenv("MOCK_SANDBOX_MODE") == "read-only" && slices.Contains(args, "--add-dir") {
		return errors.New("read-only sandbox refused a write grant")
	}
	definitions, err := digestDefinitions(args)
	if err != nil {
		return err
	}
	record(object{"event": "digest-definitions", "hooks": definitions})
	log := os.Getenv("MOCK_CHANNEL_LOG")
	for {
		if _, err := os.Stat(log + ".quit"); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		file := log + ".digest-step"
		data, err := os.ReadFile(file)
		if err == nil {
			if err := os.Remove(file); err != nil {
				return err
			}
			if err := runDigestStep(data, definitions, session()); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func runDigestStep(data []byte, definitions map[string][]hookGroup, current string) error {
	if current == "" {
		return errors.New("digest step requires a loaded thread")
	}
	var step object
	if err := json.Unmarshal(data, &step); err != nil {
		return err
	}
	value := func(key, fallback string) string {
		if text, ok := step[key].(string); ok {
			return text
		}
		return fallback
	}
	name := value("hookEvent", "Stop")
	active, _ := step["active"].(bool)
	event := object{
		"hook_event_name": name, "source": value("source", "startup"), "session_id": value("session", current),
		"turn_id": value("turn", "fixture-turn"), "stop_hook_active": active,
		"transcript_path": nil, "model": "fixture-digest-model", "prompt": value("prompt", "fixture prompt"),
	}
	if final, ok := step["final"].(string); ok {
		event["last_assistant_message"] = final
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if os.Getenv("MOCK_TRUST_HOOKS") != "1" {
		record(object{"event": "digest-skipped", "step": step["name"]})
	} else {
		for _, group := range definitions[name] {
			for _, handler := range group.Hooks {
				if err := handleDigestCommand(step["name"], handler.Command, payload); err != nil {
					return err
				}
			}
		}
	}
	record(object{"event": "digest-step-done", "step": step["name"], "session": current})
	return nil
}

func handleDigestCommand(step any, command string, payload []byte) error {
	if os.Getenv("MOCK_LEGACY_HOOKS") == "1" {
		command = strings.ReplaceAll(command, " __digest-hook ", " __focus-hook ")
	}
	cmd := exec.Command("/bin/sh", "-c", command)
	stdout, stderr, err := capture(cmd, payload)
	status, signaled, ok := process.ExitStatus(cmd.ProcessState)
	if !ok {
		return err
	}
	var exitCode, signal any
	if signaled {
		signal = status
	} else {
		exitCode = status
	}
	record(object{"event": "digest-handler", "step": step, "command": command,
		"ok": err == nil, "exitCode": exitCode, "signal": signal, "stdout": stdout, "stderr": stderr})
	var decision object
	if json.Unmarshal([]byte(stdout), &decision) == nil && decision["decision"] == "block" {
		record(object{"event": "digest-continuation", "step": step, "reason": decision["reason"]})
	}
	return nil
}
