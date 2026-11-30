package main

import (
	"bytes"
	"context"
	"encoding/json"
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
	if slices.Equal(os.Args[1:], []string{"--version"}) {
		fmt.Println("1.5.2")
		return nil
	}
	root, launcher := os.Getenv("TMT_PI_FIXTURE_DIR"), os.Getenv("TMT_EXECUTABLE")
	if !filepath.IsAbs(root) || !filepath.IsAbs(launcher) || !slices.Contains([]string{"tmt", "tmt-go"}, filepath.Base(launcher)) {
		return fmt.Errorf("expected private fixture root and exact launcher")
	}
	if session := os.Getenv("TMT_PI_FIXTURE_INDEPENDENT"); session != "" {
		return independent(root, launcher, session)
	}
	scopeEnv := os.Getenv("TMT_PI_FIXTURE_SCOPE")
	if !slices.Contains([]string{"TMT_LAUNCH_OBSERVATION", "TMT_GO_HOOK_LAUNCH"}, scopeEnv) {
		return fmt.Errorf("expected explicit fixture scope key")
	}
	scope := os.Getenv(scopeEnv)
	ready, err := json.Marshal(map[string]any{"argv": os.Args[1:], "launch": json.RawMessage(scope), "pid": os.Getpid()})
	if err != nil {
		return err
	}
	if err := publish(root, "ready", ready); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for _, name := range []string{"forged", "startup", "stop"} {
		for {
			if _, err := os.Stat(filepath.Join(root, name)); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		}
		if name == "stop" {
			return nil
		}
		payload := []byte(`{"event":"session_start","session_id":"11111111-1111-4111-8111-111111111111","reason":"startup","startup_ready":true}`)
		cmd := exec.CommandContext(ctx, launcher, "__hook", "pi")
		cmd.Stdin = bytes.NewReader(payload)
		if node := os.Getenv("TMT_PI_FIXTURE_NODE"); name == "startup" && node != "" {
			index := slices.Index(os.Args[1:], "--extension")
			if index < 0 || index+2 >= len(os.Args) {
				return fmt.Errorf("missing managed Pi extension")
			}
			bridge := os.Args[index+2]
			relative, err := filepath.Rel(root, bridge)
			if err != nil || !filepath.IsLocal(relative) || filepath.Base(bridge) != "tmt-pi-extension-ready.mjs" {
				return fmt.Errorf("expected ready Pi extension under the private fixture root")
			}
			cmd = exec.CommandContext(ctx, node, "--input-type=module", "-e", invokeBridge, bridge)
		}
		if name == "forged" {
			var change map[string]any
			if err := json.Unmarshal([]byte(scope), &change); err != nil {
				return err
			}
			if scopeEnv == "TMT_GO_HOOK_LAUNCH" {
				owner, ok := change["owner"].(map[string]any)
				if !ok || owner["StartIdentity"] == nil {
					return fmt.Errorf("expected exact Go owner coordinates")
				}
				owner["StartIdentity"] = "not-the-owner"
			} else {
				change["owner_start"] = "not-the-owner"
			}
			forged, err := json.Marshal(change)
			if err != nil {
				return err
			}
			cmd.Env = append(os.Environ(), scopeEnv+"="+string(forged))
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s hook failed: %w: %s", name, err, out)
		}
		if err := publish(root, name+".done", out); err != nil {
			return err
		}
	}
	return nil
}

// Emulate only the Pi API used to register and run a startup callback.
const invokeBridge = `
import { pathToFileURL } from "node:url";
const { default: install } = await import(pathToFileURL(process.argv[1]).href);
const callbacks = new Map();
install({on: (name, callback) => callbacks.set(name, callback)});
callbacks.get("session_start")({reason: "startup"}, {
  mode: "tui",
  isIdle: () => true,
  sessionManager: {getSessionId: () => "11111111-1111-4111-8111-111111111111"},
});
`

func publish(root, name string, data []byte) error {
	path := filepath.Join(root, name)
	if err := os.WriteFile(path+".tmp", data, 0600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

// independent is a Pi started by hand in the pane, outside any tmt launch:
// its startup callback carries no launch scope (native PiObservation with
// no owner or startup input).
func independent(root, launcher, session string) error {
	if err := publish(root, "independent-ready", []byte(fmt.Sprint(os.Getpid()))); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for _, name := range []string{"independent-start", "independent-stop"} {
		for {
			if _, err := os.Stat(filepath.Join(root, name)); err == nil {
				break
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ticker.C:
			}
		}
		if name == "independent-stop" {
			return nil
		}
		payload, err := json.Marshal(map[string]any{"event": "session_start", "session_id": session, "reason": "startup"})
		if err != nil {
			return err
		}
		cmd := exec.CommandContext(ctx, launcher, "__hook", "pi")
		cmd.Stdin = bytes.NewReader(payload)
		env := make([]string, 0, len(os.Environ()))
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(kv, "TMT_LAUNCH_OBSERVATION=") && !strings.HasPrefix(kv, "TMT_GO_HOOK_LAUNCH=") {
				env = append(env, kv)
			}
		}
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("independent startup hook failed: %w: %s", err, out)
		}
		if err := publish(root, name+".done", out); err != nil {
			return err
		}
	}
	return nil
}
