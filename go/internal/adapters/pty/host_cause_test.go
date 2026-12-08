package pty

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type causeRunner func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (f causeRunner) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return f(ctx, spec)
}

// Native's built-in host says why a member's snapshot failed, one reason
// per condition (host/pty.rs decode_state :164-190, verify_pair :382-396,
// snapshot_from :595-642), as HostError::Evidence: "Host driver pty:
// <reason>." (host.rs :432). The reason reaches the reader; the error is
// still the unverified terminal for a caller that only asks that.
func TestMemberSnapshotSaysNativesReasonPerCondition(t *testing.T) {
	self := uint32(os.Getpid())
	gone := 99990
	for ; gone > 90000 && !sys.ProcessGone(gone); gone-- {
	}
	if !sys.ProcessGone(gone) {
		t.Skip("no unheld process ID in the probed range")
	}
	ended := &ptyprotocol.Exit{}
	broken := "{not a marker"
	parentOf := func(parent uint32) causeRunner {
		return func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			return ports.Bounded{Stdout: []byte(fmt.Sprintf("%d %d\n", gone, parent))}, nil
		}
	}
	// One ps row per asked process: alive, with a start that is not the
	// recorded one.
	started := causeRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		var rows string
		for i, arg := range spec.Args {
			if arg == "-p" && i+1 < len(spec.Args) {
				for _, pid := range strings.Split(spec.Args[i+1], ",") {
					rows += pid + " Mon Jan  1 00:00:00 2001 S\n"
				}
			}
		}
		return ports.Bounded{Stdout: []byte(rows)}, nil
	})
	failing := causeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{}, errors.New("fixture: ps failed")
	})
	binding := core.Binding{PaneID: "pty_0123456789abcdef0123456789abcdef", PanePID: uint64(gone),
		Server: core.ServerEvidence{Host: "pty", PID: uint64(self), StartTime: "another start"}}
	for _, tc := range []struct {
		name   string
		reply  ptyprotocol.ControlReply
		runner causeRunner
		want   string
	}{
		{"not a state reply", ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyCapabilities}, failing,
			"Host driver pty: the supervisor did not return state."},
		{"a marker that does not parse", ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, Ended: ended, Marker: &broken}, failing,
			"Host driver pty: the supervisor returned an invalid marker."},
		{"a relaunched launcher that has not bound", ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, PanePID: uint32(gone), Relaunching: true}, failing,
			"Host driver pty: a relaunched launcher has not bound yet."},
		{"the pane's parent cannot be read", ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, PanePID: uint32(gone)}, failing,
			"Host driver pty: the pane ancestry is unverified."},
		{"the pane is another process's child", ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, PanePID: uint32(gone)}, parentOf(1),
			"Host driver pty: the supervisor is not the pane process owner."},
		// HostError::Process: a failed read of the starts is the command's
		// own failure, with no host prefix (process.rs :122-131).
		{"the starts cannot be read", ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, Ended: ended},
			func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
				return ports.Bounded{}, context.DeadlineExceeded
			},
			"External command failed: Timeout"},
		{"another supervisor process", ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: 1, Ended: ended}, started,
			"Host driver pty: the supervisor incarnation changed."},
		{"the supervisor's start is another", ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, Ended: ended}, started,
			"Host driver pty: the supervisor incarnation changed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := snapshotFromState(t.Context(), binding, tc.reply, tc.runner)
			if err == nil || HostErrorText(err) != tc.want {
				t.Fatalf("snapshot error = %v, host text %q; want %q", err, HostErrorText(err), tc.want)
			}
			if !errors.Is(err, ErrTerminalUnverified) {
				t.Errorf("%v is no longer the unverified terminal", err)
			}
		})
	}
}
