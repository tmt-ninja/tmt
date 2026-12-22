//go:build darwin || linux

package tmux

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestOptionRenameWriterBuildBoundary(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		for _, flavor := range []struct {
			name    string
			tags    []string
			writers int
		}{
			{"default", nil, 0},
			{"merged", []string{"nativecompat"}, 1},
			{"trial", []string{"nativecompat", "trial"}, 0},
		} {
			t.Run(goos+"/"+flavor.name, func(t *testing.T) {
				buildContext := build.Default
				buildContext.GOOS, buildContext.BuildTags = goos, flavor.tags
				pkg, err := buildContext.ImportDir(".", 0)
				if err != nil {
					t.Fatal(err)
				}
				writers := 0
				for _, file := range pkg.GoFiles {
					tree, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
					if err != nil {
						t.Fatal(err)
					}
					for _, declaration := range tree.Decls {
						if method, ok := declaration.(*ast.FuncDecl); ok && method.Name.Name == "CommitOptionRename" {
							writers++
						}
					}
				}
				if writers != flavor.writers {
					t.Fatalf("CommitOptionRename declarations = %d, want %d", writers, flavor.writers)
				}
			})
		}
	}
}

func TestPrepareOptionRenameOnlyReadsPrivateRetiredPane(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	server.Run("set-option", "-s", retiredOptionNamespace+"server-id", testServerID)
	coordinates := strings.Fields(server.Run("display-message", "-p", "-t", pane, "#{pid} #{start_time} #{pane_pid}"))
	if len(coordinates) != 3 {
		t.Fatalf("invalid private server and pane coordinates: %q", coordinates)
	}
	serverPID, serverErr := strconv.Atoi(coordinates[0])
	panePID, paneErr := strconv.Atoi(coordinates[2])
	if serverErr != nil || paneErr != nil || serverPID < 1 || panePID < 1 {
		t.Fatalf("invalid private process IDs: %q", coordinates)
	}
	starts, err := (runtime.Observer{Process: client.Process}).ObserveStarts(t.Context(), []int{serverPID, panePID})
	if err != nil || !starts[serverPID].Valid() || !starts[panePID].Valid() {
		t.Fatalf("private incarnations = %+v: %v", starts, err)
	}
	identity := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{
		ID: "22222222-2222-4222-8222-222222222222", IdentityID: identity.ID, PaneID: pane, PanePID: uint64(panePID),
		Server:          core.ServerEvidence{Host: "tmux", ID: testServerID, Socket: server.Socket, PID: uint64(serverPID), StartTime: coordinates[1]},
		PaneIncarnation: new(starts[panePID].Start),
	}
	raw := fmt.Sprintf(`{"version":1,"globalIdentity":{"name":"Worker","canonicalName":"worker","identityId":%q,"bindingId":%q,"serverId":%q,"panePid":%d},"trace":%q}`,
		identity.ID, binding.ID, testServerID, panePID, workspaceSessionSeparator)
	atLimit := strings.TrimSuffix(raw, "}") + `,"padding":""}`
	atLimit = strings.TrimSuffix(atLimit, `"}`) + strings.Repeat("x", retiredOptionLimit-len(atLimit)) + `"}`
	const badge = "Worker # [idle]"
	const border = "#{?@tmux-team.badge, [#{@tmux-team.badge}],} #{pane_title}"
	server.Run("set-option", "-p", "-t", pane, retiredBadgeOption, badge)
	server.Run("set-option", "-p", "-t", pane, retiredBorderOption, border)
	// Native's side is recorded (nativegolden): the peer links the native
	// option rename proof, which only reads the private server.
	oracle := nativegolden.Peer(t, "TMT_GO_OPTION_RENAME_ORACLE")
	private := t.TempDir()
	compareNative := func(t *testing.T, expected string, current core.Binding) {
		t.Helper()
		t.Run("native", func(t *testing.T) {
			if !flavor.NativeCompatible {
				t.Skip("native's recorded side is the nativecompat build's")
			}
			got := nativegolden.Bytes(t, "proof", nil, func() []byte {
				return runNativeOptionProof(t, oracle, server.Socket, private, current, serverPID, panePID, pane, string(identity.ID))
			})
			if string(got) != expected+"\n" {
				t.Fatalf("native proof result = %q, want %s", got, expected)
			}
		})
	}
	snapshot := func() [2]string {
		return [2]string{server.Run("show-options", "-s"), server.Run("show-options", "-p", "-t", pane)}
	}
	for _, row := range []struct {
		name, marker, status string
		change               func(*core.Binding)
	}{
		{"missing", "", "skipped", nil},
		{"exact", raw, "proved", nil},
		{"8192 bytes", atLimit, "proved", nil},
		{"oversized", strings.TrimSuffix(atLimit, "}") + " }", "refused", nil},
		{"wrong name", strings.Replace(raw, "Worker", "Other", 1), "refused", nil},
		{"wrong server start", raw, "refused", func(b *core.Binding) { b.Server.StartTime += "0" }},
		{"missing incarnation", raw, "refused", func(b *core.Binding) { b.PaneIncarnation = nil }},
		{"reused pane PID", raw, "refused", func(b *core.Binding) { b.PaneIncarnation = new("ps-v1:Sat Jan 1 00:00:00 2000") }},
	} {
		t.Run(row.name, func(t *testing.T) {
			if row.marker != "" {
				server.Run("set-option", "-p", "-t", pane, retiredAgentOption, row.marker)
			}
			current := binding
			if row.change != nil {
				row.change(&current)
			}
			before := snapshot()
			proof, err := client.PrepareOptionRename(t.Context(), identity, current)
			switch row.status {
			case "skipped":
				if proof != nil || err != nil {
					t.Fatalf("missing marker = %+v (%v)", proof, err)
				}
			case "proved":
				if err != nil || proof == nil || proof.server != binding.Server || proof.pane != (ports.PaneRef{Server: server.Socket, PaneID: pane}) ||
					proof.raw != row.marker || !proof.serverProcess.Same(starts[serverPID]) || !proof.paneProcess.Same(starts[panePID]) ||
					proof.badge == nil || *proof.badge != badge || proof.border == nil || *proof.border != border {
					t.Fatalf("exact retired proof = %+v (%v)", proof, err)
				}
			case "refused":
				if proof != nil || err == nil {
					t.Fatalf("drifted proof = %+v (%v)", proof, err)
				}
			}
			compareNative(t, row.status, current)
			if after := snapshot(); after != before {
				t.Fatal("preparing a retired option proof changed private tmux options")
			}
		})
	}
}

func runNativeOptionProof(t *testing.T, oracle, socket, private string, current core.Binding, serverPID, panePID int, pane, identity string) []byte {
	t.Helper()
	start := ""
	if current.PaneIncarnation != nil {
		start = *current.PaneIncarnation
	}
	args := []string{socket, current.Server.ID, strconv.Itoa(serverPID), current.Server.StartTime,
		pane, strconv.Itoa(panePID), start, identity, string(current.ID)}
	env := append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(private, "xdg"), "TMT_HOME="+filepath.Join(private, "native"),
		"TMT_GO_HOME="+filepath.Join(private, "go"), "PATH="+clitest.ToolPath,
		"TMPDIR="+filepath.Dir(socket), "LC_ALL=C")
	result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
		Path: oracle, Args: args, Env: env, Dir: private, Timeout: 5 * time.Second, MaxOut: 4096,
	})
	if err != nil || result.ExitCode != 0 || result.Truncated || len(result.Stderr) != 0 {
		t.Fatalf("native proof result = %d %q / %q (%v)", result.ExitCode, result.Stdout, result.Stderr, err)
	}
	return result.Stdout
}
