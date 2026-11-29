//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestAwaitMemberLaunchPinsSupervisorAndExactMarker(t *testing.T) {
	address, pid := launchControlFixture(t)
	root := home.Root{Dir: filepath.Dir(filepath.Dir(address.Name))}
	if _, err := AwaitMemberLaunch(t.Context(), root, "launch", uint64(os.Getpid()+1)); !errors.Is(err, ErrTerminalUnverified) {
		t.Fatalf("wrong supervisor peer: %v", err)
	}
	ready := connectMemberService(t, address)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	result := startLaunchWait(ctx, root, "launch")
	if !memberControl(t, ready, ptyprotocol.Control{Tag: ptyprotocol.ControlWaitLauncher}).Applied ||
		!memberControl(t, ready, ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf, PanePID: pid, Key: "worker", Marker: "exact committed marker"}).Applied ||
		!memberControl(t, ready, ptyprotocol.Control{Tag: ptyprotocol.ControlLaunchReady, PanePID: pid}).Applied {
		t.Fatal("exact member failed to acknowledge readiness")
	}
	got := <-result
	if got.err != nil || got.value.Exited != nil || got.value.Marker != "exact committed marker" {
		t.Fatalf("launch: %+v, %v", got.value, got.err)
	}
}

func TestAwaitMemberLaunchReturnsKnownExitWithSafeTail(t *testing.T) {
	address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{
		"-c", "read line; printf '\\033[31mvisible\\007\\tending\\n'; exit 9",
	}}, 90*time.Second)
	root := home.Root{Dir: filepath.Dir(filepath.Dir(address.Name))}
	client := connectMemberService(t, address)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	result := startLaunchWait(ctx, root, "job")
	if !memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlWaitLauncher}).Applied {
		t.Fatal("launcher listener was not acknowledged")
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	got := <-result
	if got.err != nil || got.value.Marker != "" || got.value.Exited == nil ||
		*got.value.Exited != (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 9}) ||
		got.value.Output != "\n[31mvisible\tending\n" {
		t.Fatalf("known startup exit: %+v, %v", got.value, got.err)
	}
}

func TestAwaitMemberLaunchCancellationKeepsMemberRunning(t *testing.T) {
	address, pid := launchControlFixture(t)
	root := home.Root{Dir: filepath.Dir(filepath.Dir(address.Name))}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := startLaunchWait(ctx, root, "launch")
	client := connectMemberService(t, address)
	if !memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlWaitLauncher}).Applied {
		t.Fatal("launch listener was not acknowledged")
	}
	cancel()
	got := <-result
	if !errors.Is(got.err, context.Canceled) || got.value != (MemberLaunchResult{}) {
		t.Fatalf("canceled launch wait: %+v, %v", got.value, got.err)
	}
	state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
	if state.PanePID != pid || state.Ended != nil {
		t.Fatalf("canceled wait affected launch: %+v", state)
	}
}

type launchWaitResult struct {
	value MemberLaunchResult
	err   error
}

func startLaunchWait(ctx context.Context, root home.Root, id string) <-chan launchWaitResult {
	result := make(chan launchWaitResult, 1)
	go func() {
		value, err := AwaitMemberLaunch(ctx, root, id, uint64(os.Getpid()))
		result <- launchWaitResult{value: value, err: err}
	}()
	return result
}
