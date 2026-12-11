//go:build (darwin || linux) && nativecompat && !trial

package tmux

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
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
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Native's side is recorded (nativegolden): the peer links the native option
// rename. A recording run also proves native's effects on the private server;
// a replay checks native's commit outcome.
func TestCommitOptionRenameMatchesNativeOnPrivateSocket(t *testing.T) {
	for _, scenario := range []string{"exact", "equal current marker", "current conflict", "retired marker drift", "user border", "replaced PID"} {
		t.Run(scenario, func(t *testing.T) {
			t.Run("Go", func(t *testing.T) {
				exercisePrivateOptionRenameCommit(t, scenario, false)
			})
			t.Run("native", func(t *testing.T) {
				if !flavor.NativeCompatible {
					t.Skip("native's recorded side is the nativecompat build's")
				}
				exercisePrivateOptionRenameCommit(t, scenario, true)
			})
		})
	}
}

func exercisePrivateOptionRenameCommit(t *testing.T, scenario string, native bool) {
	t.Helper()
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	unrelated := strings.TrimSpace(server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-t", "t:"))
	coords := strings.Fields(server.Run("display-message", "-p", "-t", pane, "#{pid} #{start_time} #{pane_pid}"))
	if len(coords) != 3 {
		t.Fatalf("invalid private pane coordinates %q", coords)
	}
	panePID, err := strconv.Atoi(coords[2])
	if err != nil {
		t.Fatal(err)
	}
	serverPID, err := strconv.Atoi(coords[0])
	if err != nil {
		t.Fatal(err)
	}
	paneStart, err := (runtime.Observer{Process: client.Process}).Observe(t.Context(), panePID)
	if err != nil || !paneStart.Incarnation.Valid() {
		t.Fatalf("pane incarnation = %+v (%v)", paneStart, err)
	}
	identity := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{
		ID: "22222222-2222-4222-8222-222222222222", IdentityID: identity.ID, PaneID: pane, PanePID: uint64(panePID),
		Server:          core.ServerEvidence{Host: "tmux", ID: testServerID, Socket: server.Socket, PID: uint64(serverPID), StartTime: coords[1]},
		PaneIncarnation: &paneStart.Incarnation.Start,
	}
	// Literal "#", quotes, backslashes and a command separator must survive
	// both the format comparison and the tmux command parser as data.
	raw := fmt.Sprintf(`{"version":1,"globalIdentity":{"name":"Worker","canonicalName":"worker","identityId":%q,"bindingId":%q,"serverId":%q,"panePid":%d},"note":%q}`,
		identity.ID, binding.ID, testServerID, panePID, "#; \" \\")
	const badge = "Worker #, [idle]"
	const suffix = " #{pane_title}"
	oldBorder := retiredBorderPrefix + suffix
	set := func(option, value string) { server.Run("set-option", "-p", "-t", pane, option, value) }
	server.Run("set-option", "-s", retiredOptionNamespace+"server-id", testServerID)
	set(retiredAgentOption, raw)
	set(retiredBadgeOption, badge)
	set(retiredBorderOption, oldBorder)
	set(badgeBorder, oldBorder)
	server.Run("set-option", "-p", "-t", unrelated, AgentOption, "unrelated pane marker")

	ctx, cancel := context.WithTimeout(t.Context(), optionRenamePaneBudget)
	defer cancel()
	var commit func() (bool, error)
	if native {
		var run func() (bool, error)
		if oracle := nativegolden.Peer(t, "TMT_GO_OPTION_RENAME_ORACLE"); oracle != "" {
			args := []string{server.Socket, testServerID, coords[0], coords[1], pane, coords[2],
				paneStart.Incarnation.Start, string(identity.ID), string(binding.ID), "--commit"}
			run = prepareNativeOptionCommit(t, oracle, server.Socket, args)
		}
		commit = func() (bool, error) {
			outcome := nativegolden.Bytes(t, "commit", nil, func() []byte {
				committed, err := run()
				if err != nil {
					t.Fatal(err)
				}
				if committed {
					return []byte("committed\n")
				}
				return []byte("refused\n")
			})
			switch string(outcome) {
			case "committed\n":
				return true, nil
			case "refused\n":
				return false, nil
			}
			return false, fmt.Errorf("unexpected recorded native commit %q", outcome)
		}
	} else {
		proof, err := client.PrepareOptionRename(ctx, identity, binding)
		if err != nil || proof == nil {
			t.Fatalf("prepare = %+v (%v)", proof, err)
		}
		commit = func() (bool, error) { return client.CommitOptionRename(ctx, proof) }
	}

	switch scenario {
	case "equal current marker":
		set(AgentOption, raw)
		server.Run("set-option", "-s", ServerIDOption, testServerID)
	case "current conflict":
		set(AgentOption, "foreign current marker")
	case "retired marker drift":
		set(retiredAgentOption, strings.Replace(raw, "note", "changed", 1))
	case "user border":
		set(badgeBorder, "user border")
	case "replaced PID":
		server.Run("respawn-pane", "-k", "-t", pane)
		if got := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pane_pid}")); got == coords[2] || got == "" {
			t.Fatalf("private pane PID was not replaced: %q", got)
		}
	}
	snapshot := func() [3]string {
		return [3]string{server.Run("show-options", "-s"), server.Run("show-options", "-p", "-t", pane),
			server.Run("show-options", "-p", "-t", unrelated)}
	}
	before := snapshot()
	committed, err := commit()
	want := scenario == "exact" || scenario == "equal current marker"
	if err != nil || committed != want {
		t.Fatalf("commit result = %t (%v), want %t", committed, err, want)
	}
	if native && !nativegolden.Recording() {
		return // Nothing ran: the recording run proved native's effects.
	}
	after := snapshot()
	if !committed {
		if before != after {
			t.Fatal("a refused rename changed private option bytes")
		}
		return
	}
	if before[2] != after[2] {
		t.Fatal("rename changed another pane")
	}
	for _, key := range []string{ServerIDOption, retiredOptionNamespace + "server-id"} {
		if got := server.Run("show-options", "-sqv", key); got != testServerID+"\n" {
			t.Fatalf("server option %s = %q", key, got)
		}
	}
	for key, value := range map[string]string{AgentOption: raw + "\n", BadgeOption: badge + "\n",
		badgeBorder: badgeBorderPart + suffix + "\n", badgeBorderOwner: badgeBorderPart + suffix + "\n",
		retiredAgentOption: "", retiredBadgeOption: "", retiredBorderOption: ""} {
		if got := server.Run("show-options", "-p", "-qv", "-t", pane, key); got != value {
			t.Fatalf("pane option %s = %q, want %q", key, got, value)
		}
	}
}

func prepareNativeOptionCommit(t *testing.T, oracle, socket string, args []string) func() (bool, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	t.Cleanup(cancel)
	private := t.TempDir()
	cmd := exec.CommandContext(ctx, oracle, args...)
	cmd.Dir = private
	cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(private, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(private, "xdg"), "TMT_HOME="+filepath.Join(private, "native"),
		"TMT_GO_HOME="+filepath.Join(private, "go"), "PATH="+clitest.ToolPath,
		"TMPDIR="+filepath.Dir(socket), "LC_ALL=C")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			cancel()
			_ = cmd.Wait()
		}
	})
	reader := bufio.NewReader(io.LimitReader(output, 4096))
	if line, err := reader.ReadString('\n'); err != nil || line != "prepared\n" {
		t.Fatalf("native proof = %q (%v)", line, err)
	}
	return func() (bool, error) {
		_, writeErr := io.WriteString(input, "commit\n")
		closeErr := input.Close()
		line, readErr := reader.ReadString('\n')
		extra, tailErr := io.ReadAll(reader)
		waitErr := cmd.Wait()
		waited = true
		if writeErr != nil || closeErr != nil || readErr != nil || tailErr != nil || waitErr != nil || stderr.Len() != 0 || len(extra) != 0 {
			return false, fmt.Errorf("native commit = %q, stderr %q, pipe errors %v/%v/%v/%v, exit %v", line, stderr.Bytes(),
				writeErr, closeErr, readErr, tailErr, waitErr)
		}
		switch line {
		case "committed\n":
			return true, nil
		case "refused\n":
			return false, nil
		default:
			return false, fmt.Errorf("unexpected native commit response %q", line)
		}
	}
}
