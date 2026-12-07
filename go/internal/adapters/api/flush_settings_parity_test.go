package api

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// globalConfigFile is the configuration file `config set --global` wrote
// under dir, found by content so each runtime keeps its own layout.
func globalConfigFile(t *testing.T, dir string) string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			return err
		}
		if data, err := os.ReadFile(path); err == nil && strings.Contains(string(data), `"pasteEnterDelayMs"`) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil || len(found) != 1 {
		t.Fatalf("expected one written configuration file under %s: %v (%v)", dir, found, err)
	}
	return found[0]
}

// Native api.rs:816-834 loads delivery settings for digest.checklist.flush
// before storage opens: an unreadable configuration refuses with
// CONFIG_ERROR and leaves no database behind.
func TestAPIChecklistFlushBrokenConfigMatchesNativeBytes(t *testing.T) {
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		if res := w.runCli(nil, "config", "set", "--global", "pasteEnterDelayMs", "250"); res.ExitCode != 0 {
			t.Fatalf("config set = %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
		}
		config := globalConfigFile(t, w.sandbox)
		if _, err := os.Stat(w.database); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("config set opened storage: %v", err)
		}
		if err := os.WriteFile(config, []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
		res := w.api("digest.checklist.flush", map[string]any{"identityId": randomUUID(t), "whenBusy": false})
		if _, err := os.Stat(w.database); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("flush opened storage despite the configuration error: %v", err)
		}
		answers[w.rt.name] = fmt.Sprintf("%d %s", res.status, strings.TrimSpace(string(res.stdout)))
		if !strings.Contains(answers[w.rt.name], `"code":"CONFIG_ERROR"`) {
			t.Fatalf("%s flush with a broken config = %s", w.rt.name, answers[w.rt.name])
		}
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Errorf("broken-config flush differs\n    go: %s\nnative: %s", answers["go"], native)
	}
}

// Native api.rs:947-955 passes paste_enter_delay_ms to digest::flush with no
// cap, and every flush paste waits it before submitting: a configured 1.5 s
// delay holds a delivered live flush at least that long on both runtimes.
func TestAPIChecklistFlushLivePasteDelayMatchesNative(t *testing.T) {
	const message = "Held for the delayed flush"
	const delay = 1500 * time.Millisecond
	answers := map[string]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		if res := w.run(w.outside, nil, "config", "set", "--global", "pasteEnterDelayMs", "1500"); res.ExitCode != 0 {
			t.Fatalf("config set = %d %s %s", res.ExitCode, res.Stdout, res.Stderr)
		}
		delivered, call := digestLiveWorld(t, w, message)
		started := time.Now()
		status, answer := call("", "digest.checklist.flush", fmt.Sprintf(`{"identityId":%q,"whenBusy":false}`, w.memberID), "")
		elapsed := time.Since(started)
		if status != 0 || !strings.Contains(answer, `"state":"delivered"`) {
			t.Fatalf("%s delayed flush = %d %s", w.rt.name, status, answer)
		}
		pane := deliveredText(t, delivered, message, true)
		if pane != "received=true message=true receipt=true" {
			t.Fatalf("%s did not deliver one replyable checklist: %s", w.rt.name, pane)
		}
		if elapsed < delay {
			t.Fatalf("%s flush returned after %s, before the configured %s paste-enter delay", w.rt.name, elapsed, delay)
		}
		answers[w.rt.name] = fmt.Sprintf("delayed=%t | pane %s", elapsed >= delay, pane)
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Errorf("delayed flush differs\n    go: %s\nnative: %s", answers["go"], native)
	}
}
