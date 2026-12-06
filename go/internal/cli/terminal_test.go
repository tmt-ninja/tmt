package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestTerminalListShowsWhatRunsAndTheReference is native
// terminal_command.rs terminals_list_with_what_runs_and_the_reference_a_message_uses.
func TestTerminalListShowsWhatRunsAndTheReference(t *testing.T) {
	row := func(id string, busy bool, program, name *string) terminalRow {
		created, shell := uint64(0), "zsh"
		return terminalRow{TerminalID: &id, Busy: &busy, CreatedMs: &created, Name: name, Shell: &shell, Program: program}
	}
	report := terminalListReport{member: "worker", now: time.UnixMilli(600_000), terminals: []terminalRow{
		row("term_a", false, nil, new("build")), row("term_b", true, new("cargo"), nil),
	}}
	var out bytes.Buffer
	if err := report.Human(&out); err != nil {
		t.Fatal(err)
	}
	want := "TERMINALS 2\n  build  idle zsh    10m ago  tmt/terminal/term_a\n  -      busy cargo  10m ago  tmt/terminal/term_b\n"
	if out.String() != want {
		t.Fatalf("list = %q\nwant   %q", out.String(), want)
	}
	out.Reset()
	if err := (terminalListReport{member: "worker"}).Human(&out); err != nil || out.String() != "worker has no extra terminals.\n" {
		t.Fatalf("empty list = %q, %v", out.String(), err)
	}
}

// TestTerminalCommandRefusalsMatchNative pairs `terminal ls|read` refusals
// that need no live terminal (#7185, R2): an unknown member, a malformed
// reference, an absent terminal, human and JSON. The live screen and list
// are paired through the API in TestAPITerminalReadMatchesNativeBytes.
func TestTerminalCommandRefusalsMatchNative(t *testing.T) {
	oracle := os.Getenv("TMT_GO_PARITY_NATIVE")
	if !flavor.NativeCompatible {
		oracle = ""
	}
	scratch, err := os.MkdirTemp("/tmp", "tmtgo-term-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(scratch) })
	env := []string{
		"HOME=" + scratch, "PATH=/usr/bin:/bin", "TMUX_TMPDIR=" + scratch,
		"XDG_CONFIG_HOME=" + filepath.Join(scratch, "config"),
		"XDG_DATA_HOME=" + filepath.Join(scratch, "data"), "XDG_STATE_HOME=" + filepath.Join(scratch, "state"),
		"XDG_CACHE_HOME=" + filepath.Join(scratch, "cache"),
	}
	for _, entry := range append(slices.Clone(env), "TMT_HOME="+filepath.Join(scratch, "native-unused")) {
		key, value, _ := strings.Cut(entry, "=")
		t.Setenv(key, value)
	}
	absent := "tmt/terminal/term_" + strings.Repeat("0", 32)
	cases := [][]string{
		{"terminal", "ls", "ghost"}, {"terminal", "read", "nope"}, {"terminal", "read", absent},
		{"terminal", "read", "term_" + strings.Repeat("A", 32)},
	}
	var mismatches []string
	for i, base := range cases {
		for _, args := range [][]string{base, append(slices.Clone(base), "--json")} {
			goRoot := filepath.Join(scratch, fmt.Sprintf("go-%d-%d", i, len(args)))
			if err := os.Mkdir(goRoot, 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv(flavor.EnvHome, goRoot)
			var stdout, stderr bytes.Buffer
			app := application{hookFlusherExecutable: filepath.Join(scratch, "unmanaged")}
			status := app.run(t.Context(), args, &stdout, &stderr)
			got := fmt.Sprintf("status=%d\nstdout=%s\nstderr=%s", status, stdout.String(), stderr.String())
			if status == 0 {
				t.Fatalf("Go %v succeeded: %s", args, got)
			}
			if oracle == "" {
				continue
			}
			nativeRoot := filepath.Join(scratch, fmt.Sprintf("native-%d-%d", i, len(args)))
			if err := os.Mkdir(nativeRoot, 0o700); err != nil {
				t.Fatal(err)
			}
			result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
				Path: oracle, Args: args, Dir: scratch, Env: append(slices.Clone(env), "TMT_HOME="+nativeRoot),
				Timeout: 8 * time.Second, MaxOut: 64 << 10,
			})
			if err != nil {
				t.Fatalf("native %v: %v", args, err)
			}
			want := fmt.Sprintf("status=%d\nstdout=%s\nstderr=%s", result.ExitCode, result.Stdout, result.Stderr)
			if got != want {
				mismatches = append(mismatches, fmt.Sprintf("%v\nGo:     %q\nnative: %q", args, got, want))
			}
		}
	}
	if len(mismatches) > 0 {
		t.Fatalf("%d terminal refusals differ from native:\n%s", len(mismatches), strings.Join(mismatches, "\n"))
	}
}
