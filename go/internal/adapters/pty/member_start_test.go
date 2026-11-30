//go:build darwin || linux

package pty

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestStartMemberReturnsExactCommittedBinding(t *testing.T) {
	root := shortMemberRoot(t)
	exe := memberStartFixture(t, root)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	started, err := StartMember(ctx, root, exe, []string{"bind"}, root.Dir)
	if err != nil || started.IdentityID != fixtureMemberIdentity || started.BindingID != fixtureMemberBinding ||
		started.Name != "Worker" || !exactMemberPath(root, started.Pane, started.Socket) || started.CleanupWarning != "" {
		t.Fatalf("startup = %+v, %v", started, err)
	}
	client, err := dialMember(ctx, started.Socket, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.withDeadline(ctx, func() error {
		if err := client.hello(); err != nil {
			return err
		}
		if err := fixtureMemberControl(client, ptyprotocol.Control{Tag: ptyprotocol.ControlClose}); err != nil {
			return err
		}
		for {
			if _, err := client.receive(); err != nil {
				return nil
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	waitMemberFixtureDone(t, ctx, root)
}

const fixtureMemberIdentity = "4cf1ea36-5ec3-4b7d-a27a-ac4d62aa548a"
const fixtureMemberBinding = "200ac3a0-b541-4b60-bd09-d317f9d24c31"

func TestStartMemberReportsKnownExitAndClearsDiagnostics(t *testing.T) {
	root := shortMemberRoot(t)
	exe := memberStartFixture(t, root)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, err := StartMember(ctx, root, exe, []string{"exit"}, root.Dir)
	var exited *LaunchExited
	if !errors.As(err, &exited) || exited.Status != (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 9}) ||
		!strings.Contains(exited.Output, "startup proof") || started != (StartedMember{}) {
		t.Fatalf("startup = %+v, %v", started, err)
	}
	matches, err := filepath.Glob(filepath.Join(root.Dir, "pty", "*.startup.log"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("startup logs = %v, %v", matches, err)
	}
	waitMemberFixtureDone(t, ctx, root)
}

func TestStartMemberDistinguishesPreparationAndUnconfirmedAndKeepsLog(t *testing.T) {
	root := shortMemberRoot(t)
	exe := memberStartFixture(t, root)
	var refused *LaunchNotStarted
	if _, err := StartMember(t.Context(), root, "relative", nil, ""); !errors.As(err, &refused) {
		t.Fatalf("invalid executable = %v", err)
	}
	var uncertain *LaunchUnconfirmed
	if _, err := StartMember(t.Context(), root, exe, []string{"malformed"}, root.Dir); !errors.As(err, &uncertain) {
		t.Fatalf("malformed ack = %v", err)
	}
	path := filepath.Join(root.Dir, "pty", uncertain.Pane+".startup.log")
	if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), "ack diagnostic") {
		t.Fatalf("unconfirmed log = %q, %v", data, err)
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "pty", uncertain.Pane+".sock")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid ack left a member: %v", err)
	}
}

func memberStartFixture(t *testing.T, root home.Root) string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_TEST_MEMBER_START_BINARY", binary)
	t.Setenv("PATH", clitest.ToolPath)
	exe := filepath.Join(root.Dir, "fixture")
	script := "#!/bin/sh\nexec \"$TMT_TEST_MEMBER_START_BINARY\" -test.run '^TestMemberStartFixtureProcess$' -- \"$@\"\n"
	if err := os.WriteFile(exe, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestMemberStartFixtureProcess(t *testing.T) {
	var args []string
	for i, arg := range os.Args {
		if arg == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		return
	}
	if len(args) != 7 || args[0] != "__pty-serve" || args[3] != "80" || args[4] != "24" {
		t.Fatalf("unexpected supervisor argv: %v", args)
	}
	root := home.Root{Dir: os.Getenv(flavor.EnvHome)}
	cwd, cwdErr := os.Stat(".")
	expected, rootErr := os.Stat(root.Dir)
	if cwdErr != nil || rootErr != nil || args[1] != filepath.Join(root.Dir, "pty") || !os.SameFile(cwd, expected) {
		t.Fatalf("unexpected supervisor root or working directory: %q, %v, %v", root.Dir, cwdErr, rootErr)
	}
	if err := sys.NewDetachedSession(); err != nil {
		t.Fatal(err)
	}
	if args[6] == "malformed" {
		fmt.Fprintln(os.Stderr, "ack diagnostic")
		fmt.Fprintln(os.Stdout, "bad acknowledgment")
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	size := ptyprotocol.Size{Cols: 80, Rows: 24}
	spec := ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", "read line; printf 'startup proof\\n'; exit 9"}}
	var fixtureDone chan error
	err := ServeMember(ctx, root, args[2], size, spec, func(pid uint32) error {
		if _, err := fmt.Fprintf(os.Stdout, "ready %d\n", pid); err != nil {
			return err
		}
		fixtureDone = make(chan error, 1)
		go func() {
			err := finishMemberStartFixture(ctx, args[1], args[2], args[6], pid)
			if err != nil {
				cancel()
			}
			fixtureDone <- err
		}()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-fixtureDone; err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Dir, "fixture-done"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func finishMemberStartFixture(ctx context.Context, directory, pane, action string, pid uint32) error {
	client, err := dialMember(ctx, filepath.Join(directory, pane+".sock"), uint64(os.Getpid()))
	if err != nil {
		return err
	}
	defer client.Close()
	return client.withDeadline(ctx, func() error {
		if err := client.hello(); err != nil {
			return err
		}
		if err := fixtureMemberControl(client, ptyprotocol.Control{Tag: ptyprotocol.ControlWaitLauncher}); err != nil {
			return err
		}
		if action == "exit" {
			return client.send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
		}
		marker, err := json.Marshal(driverprotocol.Marker{
			Name: "Worker", CanonicalName: "worker", IdentityID: fixtureMemberIdentity, BindingID: fixtureMemberBinding,
			ServerID: "3fa85f64-5717-4562-b3fc-2c963f66afa6", PanePID: uint64(pid),
		})
		if err != nil {
			return err
		}
		if err := fixtureMemberControl(client, ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf, PanePID: pid, Key: "worker", Marker: string(marker)}); err != nil {
			return err
		}
		return fixtureMemberControl(client, ptyprotocol.Control{Tag: ptyprotocol.ControlLaunchReady, PanePID: pid})
	})
}

func fixtureMemberControl(client *TerminalConnection, control ptyprotocol.Control) error {
	reply, err := client.control(control)
	if err == nil && (reply.Tag != ptyprotocol.ReplyApplied || !reply.Applied) {
		err = fmt.Errorf("private fixture control refused: %+v", reply)
	}
	return err
}

func waitMemberFixtureDone(t *testing.T, ctx context.Context, root home.Root) {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Lstat(filepath.Join(root.Dir, "fixture-done")); err == nil {
			break
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("private supervisor did not finish")
		}
	}
	entries, err := os.ReadDir(filepath.Join(root.Dir, "pty"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("private supervisor left entries: %v, %v", entries, err)
	}
}
