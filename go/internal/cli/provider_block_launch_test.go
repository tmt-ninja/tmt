package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// An in-process product launch (the route of the resume channel pair) runs a
// pane whose PATH comes from this test process. A real provider CLI on a host
// directory must resolve to the blocker there, never run.
func TestInProcessLaunchReachesTheProviderBlockerNotARealCLI(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	// Model a host directory holding a "real" codex: narrow the private temp
	// tree so this directory counts as host, as ~/.local/bin does.
	host := t.TempDir()
	real := filepath.Join(host, "codex")
	if err := os.WriteFile(real, []byte("#!/bin/sh\necho REAL-CODEX-RAN\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Start the server first: its socket path must stay short.
	server := tmuxtest.Start(t)
	private := t.TempDir()
	t.Setenv("TMPDIR", private)
	// Only this directory is private, so host counts as a host directory on
	// every platform (os.TempDir and /tmp may contain both).
	t.Cleanup(providerblock.OverridePrivateRoots(private))
	guarded, err := providerblock.Guard(host + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", guarded)

	client, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(private, "codex.out")
	_, err = client.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "block", Dir: private,
		Command: ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c",
			`codex --version > "$1.tmp" 2>&1; printf 'exit=%s\n' "$?" >> "$1.tmp"; /bin/mv "$1.tmp" "$1"; sleep 5`, "probe", out},
			Env: append(tmuxtest.GuardEnv(), "HOME="+private, "PATH="+guarded)}})
	if err != nil {
		t.Fatal(err)
	}
	var got string
	for {
		if data, err := os.ReadFile(out); err == nil {
			got = string(data)
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("pane did not report: %v", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	if strings.Contains(got, "REAL-CODEX-RAN") || !strings.Contains(got, "blocked real provider codex") ||
		!strings.Contains(got, "exit=97") {
		t.Fatalf("in-process launch ran %q, want the blocker with exit 97", got)
	}
}
