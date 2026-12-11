package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// callerKindPS is a fixture reader for the caller's process table: the test
// process, then the chain above it. No provider process is ever started.
func callerKindPS(chain string, err error, scans *int) extensionTestRunner {
	return func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		if scans != nil {
			*scans++
		}
		if err != nil {
			return ports.Bounded{}, err
		}
		if chain == "block" {
			<-ctx.Done()
			return ports.Bounded{}, ctx.Err()
		}
		return ports.Bounded{Stdout: []byte(fmt.Sprintf("%d 71 /usr/local/bin/tmt\n%s", os.Getpid(), chain))}, nil
	}
}

const (
	callerShellChain    = "71 1 /bin/zsh\n"
	callerProviderChain = "71 60 /bin/zsh\n60 1 /opt/claude\n"
)

// withoutCallerKind drops whoami's callerKind member, which the native
// oracle predates (#7421), before a Go document is compared with native's.
func withoutCallerKind(document string) string {
	return callerKindMember.ReplaceAllString(document, "")
}

var callerKindMember = regexp.MustCompile(`,"callerKind":"(human|agent|unknown)"`)

func callerKindLookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		value, present := env[key]
		return value, present
	}
}

// TestCallerKindNeverReadsDoubtAsHuman pins the shared verdict (#7421):
// TMT_AGENT's presence (even empty) or a provider session variable is agent
// without a process read; a provider in the bounded ancestry is agent; a read
// that fails or outlives its budget is unknown; only a clean chain is human.
func TestCallerKindNeverReadsDoubtAsHuman(t *testing.T) {
	for _, tc := range []struct {
		name      string
		env       map[string]string
		chain     string
		err       error
		want      string
		wantScans int
	}{
		{"tmt run child", map[string]string{"TMT_AGENT": "codex"}, callerShellChain, nil, callerAgent, 0},
		{"empty TMT_AGENT is doubt", map[string]string{"TMT_AGENT": ""}, callerShellChain, nil, callerAgent, 0},
		{"provider session variable", map[string]string{"CLAUDECODE": "1"}, callerShellChain, nil, callerAgent, 0},
		{"provider started by hand", nil, callerProviderChain, nil, callerAgent, 1},
		{"plain user shell", map[string]string{"CODEX_HOME": "/fixture"}, callerShellChain, nil, callerHuman, 1},
		{"ancestry read fails", nil, "", errors.New("ps failed"), callerUnknown, 1},
		{"ancestry read outlives its budget", nil, "block", nil, callerUnknown, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scans := 0
			caller := callerSelector{lookup: callerKindLookup(tc.env), ancestry: callerKindPS(tc.chain, tc.err, &scans)}
			started := time.Now()
			if got := caller.callerKind(t.Context(), os.Getpid(), 100*time.Millisecond); got != tc.want || scans != tc.wantScans {
				t.Fatalf("callerKind = %q with %d scans, want %q with %d", got, scans, tc.want, tc.wantScans)
			}
			if elapsed := time.Since(started); elapsed > 2*time.Second {
				t.Fatalf("callerKind took %v, beyond its budget", elapsed)
			}
		})
	}
	if got := (callerSelector{}).callerKind(t.Context(), os.Getpid(), time.Second); got != callerUnknown {
		t.Fatalf("a selector without a lookup = %q, want unknown", got)
	}
}

// whoami's missing-pane failure carries callerKind beside error, so an
// extension never reads "no pane" as the recorded user (#7421).
func TestWhoamiPaneNotFoundCarriesTheCallerKind(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv(home.EnvHome, filepath.Join(world, "state"))
	// No tmux binary: caller resolution finds no pane without a subprocess.
	t.Setenv("PATH", world)
	for _, tc := range []struct {
		name  string
		env   map[string]string
		chain string
		want  string
	}{
		{"agent", map[string]string{"TMT_AGENT": "claude"}, callerShellChain, callerAgent},
		{"human", nil, callerShellChain, callerHuman},
		{"unknown", nil, "block", callerUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			app := application{caller: callerSelector{lookup: callerKindLookup(tc.env), ancestry: callerKindPS(tc.chain, nil, nil)}}
			code := app.run(t.Context(), []string{"whoami", "--json"}, &stdout, &stderr)
			var document struct {
				Error      struct{ Code string }
				CallerKind string
			}
			if code != 3 || json.Unmarshal(stdout.Bytes(), &document) != nil || document.Error.Code != "PANE_NOT_FOUND" ||
				document.CallerKind != tc.want {
				t.Fatalf("whoami exit=%d stdout=%q stderr=%q, want callerKind %q", code, stdout.String(), stderr.String(), tc.want)
			}
			// Text output and other commands' failures are unchanged.
			stdout.Reset()
			if app.run(t.Context(), []string{"whoami"}, &stdout, &stderr); strings.Contains(stdout.String()+stderr.String(), "callerKind") {
				t.Fatalf("text whoami names callerKind: %q %q", stdout.String(), stderr.String())
			}
			stdout.Reset()
			app.run(t.Context(), []string{"unbind", "--json"}, &stdout, &stderr)
			var other map[string]json.RawMessage
			if json.Unmarshal(stdout.Bytes(), &other) != nil || len(other) != 1 || other["error"] == nil {
				t.Fatalf("unbind failure document = %q, want exactly {error}", stdout.String())
			}
		})
	}
}

// Bound and unbound whoami results report the caller kind after
// sessionState, on a private tmux server with the inherited TMUX unset.
func TestWhoamiReportsTheCallerKindBoundAndUnbound(t *testing.T) {
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	target := strings.TrimSpace(server.Run("display-message", "-p", "#{session_name}:#{window_index}.#{pane_index}"))
	pid := strings.TrimSpace(server.Run("display-message", "-p", "#{pid}"))
	root, store := bindingCommandWorld(t)
	whoami := func(extra map[string]string, chain string, err error) map[string]any {
		t.Helper()
		env := map[string]string{"TMUX": server.Socket + "," + pid + ",0", "TMUX_PANE": pane}
		for key, value := range extra {
			env[key] = value
		}
		app := application{store: store, caller: callerSelector{lookup: callerKindLookup(env), ancestry: callerKindPS(chain, err, nil)}}
		inv, failure := parse([]string{"whoami", "--json"})
		if failure != nil {
			t.Fatal(failure)
		}
		report := app.runBinding(t.Context(), root, inv)
		if report.ExitStatus() != 0 {
			t.Fatalf("whoami: %+v", report.JSON())
		}
		encoded, marshalErr := json.Marshal(report.JSON())
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		if !strings.Contains(string(encoded), `"sessionState":`) || !strings.HasSuffix(string(encoded), `,"callerKind":"`+bindingTestJSON(t, report)["callerKind"].(string)+`"}`) {
			t.Fatalf("callerKind is not the member after sessionState: %s", encoded)
		}
		return bindingTestJSON(t, report)
	}
	if got := whoami(nil, callerShellChain, nil); got["bound"] != false || got["callerKind"] != callerHuman {
		t.Fatalf("unbound plain shell = %+v", got)
	}
	cli := newBindingCLI(store, callerKindLookup(map[string]string{"TMUX": server.Socket + "," + pid + ",0", "TMUX_PANE": pane}))
	cli.root = root
	inv, failure := parse([]string{"add", target, "Member", "--json"})
	if failure != nil {
		t.Fatal(failure)
	}
	if added := cli.run(t.Context(), inv); added.ExitStatus() != 0 {
		t.Fatalf("add: %+v", added.JSON())
	}
	for _, tc := range []struct {
		name  string
		env   map[string]string
		chain string
		err   error
		want  string
	}{
		{"tmt run child", map[string]string{"TMT_AGENT": "codex"}, callerShellChain, nil, callerAgent},
		{"provider started by hand", nil, callerProviderChain, nil, callerAgent},
		{"plain user shell", nil, callerShellChain, nil, callerHuman},
		{"ancestry read fails", nil, "", errors.New("ps failed"), callerUnknown},
	} {
		if got := whoami(tc.env, tc.chain, tc.err); got["bound"] != true || got["name"] != "Member" || got["callerKind"] != tc.want {
			t.Fatalf("%s: bound whoami = %+v, want callerKind %q", tc.name, got, tc.want)
		}
	}
}
