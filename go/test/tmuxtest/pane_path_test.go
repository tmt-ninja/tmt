package tmuxtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A pane must see exactly the PATH the test asked for, so a PATH lookup finds
// the test's fixture before any real provider binary on the host.
func TestPaneSeesExactlyTheRequestedPath(t *testing.T) {
	s := Start(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(bin, "pi")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	path := bin + ":/usr/bin:/bin"
	commandOut := filepath.Join(dir, "command.txt")
	shellOut := filepath.Join(dir, "shell.txt")
	s.Run("new-window", "-d", "-t", "t:", "-n", "cmd", "-e", "HOME="+dir, "-e", "PATH="+path,
		"printf '%s\\n%s\\n' \"$PATH\" \"$(command -v pi)\" > "+commandOut+"; sleep 5")
	s.Run("new-window", "-d", "-t", "t:", "-n", "shell", "-e", "HOME="+dir, "-e", "PATH="+path)
	s.Run("send-keys", "-t", "t:shell", "printf '%s\\n%s\\n' \"$PATH\" \"$(command -v pi)\" > "+shellOut, "Enter")

	want := path + "\n" + fake + "\n"
	for _, out := range []string{commandOut, shellOut} {
		got := waitFile(t, out)
		if got != want {
			t.Fatalf("%s = %q, want %q", filepath.Base(out), got, want)
		}
	}

	// No real provider binary may resolve in a pane: each name is either
	// absent or the fixture's own.
	providersOut := filepath.Join(dir, "providers.txt")
	s.Run("send-keys", "-t", "t:shell", "for p in pi claude codex gemini agy; do printf '%s=%s\\n' \"$p\" \"$(command -v $p)\"; done > "+providersOut+".tmp && mv "+providersOut+".tmp "+providersOut, "Enter")
	for _, line := range strings.Split(strings.TrimSpace(waitLines(t, providersOut, 5)), "\n") {
		name, resolved, _ := strings.Cut(line, "=")
		if resolved != "" && filepath.Dir(resolved) != bin && !strings.HasPrefix(filepath.Base(filepath.Dir(resolved)), "tmt-go-provider-block-") {
			t.Fatalf("provider %s resolves outside the fixture dir: %s", name, resolved)
		}
	}
}

func waitLines(t *testing.T, path string, lines int) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if data, err := os.ReadFile(path); err == nil && strings.Count(string(data), "\n") == lines {
			return string(data)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was not written", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if data, err := os.ReadFile(path); err == nil && strings.HasSuffix(string(data), "\n") && strings.Count(string(data), "\n") == 2 {
			return string(data)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was not written", path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A pane whose PATH has only system and host directories (no fixture) still
// cannot reach a real provider: each one resolves to the blocker or nothing.
func TestPaneOnHostPathReachesOnlyTheProviderBlocker(t *testing.T) {
	s := Start(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "providers.txt")
	path := "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:" + os.Getenv("PATH")
	s.Run("new-window", "-d", "-t", "t:", "-n", "host", "-e", "HOME="+dir, "-e", "PATH="+path)
	s.Run("send-keys", "-t", "t:host", "for p in pi claude codex gemini agy; do printf '%s=%s\\n' \"$p\" \"$(command -v $p)\"; done > "+out+".tmp && mv "+out+".tmp "+out, "Enter")
	for _, line := range strings.Split(strings.TrimSpace(waitLines(t, out, 5)), "\n") {
		name, resolved, _ := strings.Cut(line, "=")
		if resolved != "" && !strings.HasPrefix(filepath.Base(filepath.Dir(resolved)), "tmt-go-provider-block-") {
			t.Fatalf("provider %s resolves to a real binary: %s", name, resolved)
		}
	}
}

// The private server's global PATH is the guarded system path, not the host's.
func TestPrivateServerGlobalPathIsNotTheHostPath(t *testing.T) {
	s := Start(t)
	got := strings.TrimSpace(s.Run("show-environment", "-g", "PATH"))
	want := "PATH=" + mustGuard(SystemPath)
	if got != want {
		t.Fatalf("global %s, want %s", got, want)
	}
}
