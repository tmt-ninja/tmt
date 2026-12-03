//go:build darwin || linux

package tmux

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestObserveCommandDirectoryUsesExactMarkerAndWholePath(t *testing.T) {
	socket := "/private-test/command.sock"
	identity := core.Identity{ID: "member-id", Name: "Member", CanonicalName: "member"}
	server := core.ServerEvidence{Host: "tmux", ID: testServerID, Socket: socket, PID: 101, StartTime: "1700000000"}
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, Server: server, PaneID: "%7", PanePID: 102}
	cwd := "/" + strings.Repeat("folder/", 260) + "work"
	marker := fmt.Sprintf(`{"version":1,"globalIdentity":{"name":"Member","canonicalName":"member","identityId":"member-id","bindingId":"binding","serverId":"%s","panePid":102}}`, testServerID)
	for _, test := range []struct {
		name, marker, secondPath string
		oldStart                 *string
		allowed                  bool
		calls                    int
	}{
		{"exact linked appearances", marker, cwd, nil, true, 2},
		{"changed marker", strings.Replace(marker, `"binding"`, `"other"`, 1), cwd, nil, false, 2},
		{"reused PID", marker, cwd, new("old-start"), false, 2},
		{"conflicting linked cwd", marker, cwd + "-other", nil, false, 1},
		{"split raw row", marker, cwd + "\nother", nil, false, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			binding.PaneIncarnation = test.oldStart
			calls := 0
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				switch spec.Path {
				case "/fixture/tmux":
					want := []string{"-u", "-S", socket, "list-panes", "-a", "-f", "#{&&:#{==:#{pane_id},%7},#{==:0,#{m:*__TMT_FIELD_4f1c__*,#{pane_current_path}}}}", "-F", commandDirectoryFormat}
					if !slices.Equal(spec.Args, want) {
						t.Fatalf("tmux invocation = %v", spec.Args)
					}
					columns := []string{testServerID, socket, "101", "1700000000", "%7", "original:0.0", cwd,
						"sh", "102", "1", "original", "0", test.marker}
					first := strings.Join(columns, workspaceSessionSeparator)
					columns[5], columns[6], columns[9], columns[10], columns[11] = "linked:5.0", test.secondPath, "0", "linked", "5"
					return ports.Bounded{Stdout: []byte(first + "\n" + strings.Join(columns, workspaceSessionSeparator) + "\n")}, nil
				case "/bin/ps":
					if !slices.Equal(spec.Args, []string{"-p", "102", "-o", "pid=,lstart=,stat="}) {
						t.Fatalf("process invocation = %v", spec.Args)
					}
					return ports.Bounded{Stdout: []byte("102 Sat Jan  1 00:00:00 2000 S\n")}, nil
				default:
					t.Fatalf("unknown probe = %s", spec.Path)
					return ports.Bounded{}, nil
				}
			})}
			got, start, err := client.ObserveCommandDirectory(t.Context(), identity, binding)
			if err != nil || calls != test.calls || test.allowed && (got != cwd || start == "") || !test.allowed && (got != "" || start != "") {
				t.Fatalf("observed directory bytes = %d, incarnation = %q, calls = %d, error = %v", len(got), start, calls, err)
			}
		})
	}
}

func TestCommandDirectoryWireMatchesNative(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("the paired probe shares a native root")
	}
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("TMT_GO_PARITY_NATIVE is unset")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	goBinary := filepath.Join(dir, "tmt-go")
	if out, err := clitest.FixtureBuild(ctx, "-tags=nativecompat", "-o", goBinary, "../../../cmd/tmt-go").CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v\n%s", err, out)
	}
	for _, name := range []string{"home", "xdg", "state", "work"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(dir, "home"), "XDG_CONFIG_HOME="+filepath.Join(dir, "xdg"),
		"TMT_HOME="+filepath.Join(dir, "state"), "TMT_GO_HOME="+filepath.Join(dir, "state"),
		"PATH="+clitest.ToolPath, "LC_ALL=C", "SHELL=/bin/sh")
	server := tmuxtest.Start(t)
	pathFile := filepath.Join(dir, "cwd")
	readyFile := filepath.Join(dir, "ready")
	pane := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=t:", "-c", filepath.Join(dir, "work"),
		"/bin/sh", "-c", `while IFS= read -r token; do cd "$(/bin/cat "$1")" || exit; printf '%s' "$token" > "$2"; done`, "fixture", pathFile, readyFile))
	run := func(t *testing.T, binary string, args []string, input []byte) ports.Bounded {
		t.Helper()
		result, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: binary, Args: args, Env: env, Dir: dir, Stdin: input, Timeout: 10 * time.Second, MaxOut: 65_536})
		if err != nil || result.Truncated || len(result.Stderr) != 0 {
			t.Fatalf("%s %v: %v\nstdout: %s\nstderr: %s", binary, args, err, result.Stdout, result.Stderr)
		}
		return result
	}
	discovery := run(t, native, []string{"discover", "--socket", server.Socket, "--json"}, nil)
	var inventory struct {
		Candidates []struct {
			Pane, Expect string
			Adoptable    bool
		}
	}
	if err := json.Unmarshal(discovery.Stdout, &inventory); err != nil || discovery.ExitCode != 0 {
		t.Fatalf("discover fixture: exit %d, %s (%v)", discovery.ExitCode, discovery.Stdout, err)
	}
	var expect string
	for _, candidate := range inventory.Candidates {
		if candidate.Pane == pane && candidate.Adoptable {
			expect = candidate.Expect
		}
	}
	if expect == "" {
		t.Fatalf("pane %q not adoptable: %s", pane, discovery.Stdout)
	}
	add := run(t, native, []string{"add", "--save", "--socket", server.Socket, "--expect", expect, pane, "Worker", "--json"}, nil)
	var bound struct{ ID string }
	if err := json.Unmarshal(add.Stdout, &bound); err != nil || add.ExitCode != 0 || bound.ID == "" {
		t.Fatalf("bind fixture: exit %d, %s (%v)", add.ExitCode, add.Stdout, err)
	}
	for _, row := range []struct {
		name, path string
		allowed    bool
	}{
		{"ordinary", "cwd with space", true},
		{"tab-and-backslash", "tab\tback\\slash", true},
		{"newline", "line\nbreak", false},
		{"separator", "with__TMT_FIELD_4f1c__sentinel", false},
	} {
		t.Run(row.name, func(t *testing.T) {
			cwd := filepath.Join(dir, row.path)
			if err := os.Mkdir(cwd, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(pathFile, []byte(cwd), 0o600); err != nil {
				t.Fatal(err)
			}
			server.Run("send-keys", "-t", pane, "-l", "--", row.name)
			server.Run("send-keys", "-t", pane, "Enter")
			deadline := time.NewTimer(5 * time.Second)
			defer deadline.Stop()
			tick := time.NewTicker(20 * time.Millisecond)
			defer tick.Stop()
			for {
				ready, _ := os.ReadFile(readyFile)
				if string(ready) == row.name {
					break
				}
				select {
				case <-tick.C:
				case <-deadline.C:
					t.Fatalf("pane did not acknowledge cwd %q", cwd)
				}
			}
			for _, operation := range []string{"terminal.command.target", "shell.run"} {
				marker := filepath.Join(dir, "started")
				input := map[string]string{"identityId": bound.ID}
				if operation == "shell.run" {
					input["command"] = "/bin/pwd -P; : > '" + strings.ReplaceAll(marker, "'", `'"'"'`) + "'"
				}
				envelope, err := json.Marshal(map[string]any{"version": 1, "operation": operation, "input": input})
				if err != nil {
					t.Fatal(err)
				}
				var nativeJSON map[string]any
				for _, binary := range []struct{ name, path string }{{"native", native}, {"go", goBinary}} {
					t.Run(operation+"/"+binary.name, func(t *testing.T) {
						result := run(t, binary.path, []string{"api"}, envelope)
						var body map[string]any
						if err := json.Unmarshal(result.Stdout, &body); err != nil {
							t.Fatalf("%s: exit %d, %s (%v)", binary.name, result.ExitCode, result.Stdout, err)
						}
						if binary.name == "native" {
							nativeJSON = body
						}
						if row.allowed {
							if result.ExitCode != 0 || body["cwd"] != cwd {
								t.Fatalf("exit %d, cwd response %s, want %q", result.ExitCode, result.Stdout, cwd)
							}
							if operation == "shell.run" {
								if body["stdout"] != cwd+"\n" || body["exitCode"] != float64(0) {
									t.Fatalf("shell did not run in the verified directory: %s", result.Stdout)
								}
								if err := os.Remove(marker); err != nil {
									t.Fatal(err)
								}
							}
						} else {
							_, err := os.Lstat(marker)
							fault, _ := body["error"].(map[string]any)
							if result.ExitCode != 1 || fault["code"] != "SHELL_RUN_UNAVAILABLE" ||
								fault["message"] != "The member's current local directory could not be verified. Nothing was started." || !errors.Is(err, os.ErrNotExist) {
								t.Fatalf("exit %d, marker stat %v, response %s", result.ExitCode, err, result.Stdout)
							}
						}
						if binary.name == "go" && !reflect.DeepEqual(nativeJSON, body) {
							t.Fatalf("Go response %s differs from native %#v", result.Stdout, nativeJSON)
						}
					})
				}
			}
		})
	}
}
