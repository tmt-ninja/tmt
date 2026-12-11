package pty

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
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
// chainRows answers ps one process at a time from a table of
// "parent|start|state": the pid and its parent when only those are asked, the
// whole link (pid, parent, start, state) when the start is asked too, and
// exit 1 for a process that is not in the table.
func chainRows(rows map[int]string) causeRunner {
	return func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		pid, whole := "", false
		for i, arg := range spec.Args {
			if arg == "-p" && i+1 < len(spec.Args) {
				pid = spec.Args[i+1]
			}
			whole = whole || arg == "lstart="
		}
		number, err := strconv.Atoi(pid)
		if err != nil {
			return ports.Bounded{}, errors.New("fixture: one process at a time")
		}
		row, ok := rows[number]
		if !ok {
			return ports.Bounded{ExitCode: 1}, nil
		}
		fields := strings.SplitN(row, "|", 3)
		if whole {
			return ports.Bounded{Stdout: []byte(fmt.Sprintf("%d %s %s %s\n", number, fields[0], fields[1], fields[2]))}, nil
		}
		return ports.Bounded{Stdout: []byte(fmt.Sprintf("%d %s\n", number, fields[0]))}, nil
	}
}

// pinnedCases are the states in which native's chain cannot be built
// (process/ancestry.rs read_pinned_chain): each is "unverified", never an
// owner question, although the pane's own parent is the supervisor.
func pinnedCases(pane, supervisor int) map[string]causeRunner {
	at := func(second int) string { return fmt.Sprintf("Mon Jan  1 00:00:%02d 2001", second) }
	owner := strconv.Itoa(supervisor)
	return map[string]causeRunner{
		"the pane process is a zombie":           chainRows(map[int]string{pane: owner + "|" + at(2) + "|Z", supervisor: "1|" + at(1) + "|S"}),
		"the supervisor's row cannot be read":    chainRows(map[int]string{pane: owner + "|" + at(2) + "|S"}),
		"the supervisor started after its child": chainRows(map[int]string{pane: owner + "|" + at(1) + "|S", supervisor: "1|" + at(5) + "|S"}),
		"the ancestry is a cycle":                chainRows(map[int]string{pane: owner + "|" + at(2) + "|S", supervisor: strconv.Itoa(pane) + "|" + at(1) + "|S"}),
	}
}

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
		return chainRows(map[int]string{gone: fmt.Sprintf("%d|Mon Jan  1 00:00:02 2001|S", parent)})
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
		// A running pane whose own row ps cannot give (the process is gone):
		// native's chain cannot be built, which is not "another owner".
		{"the pane's row cannot be read", ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, PanePID: uint32(gone)},
			func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
				return ports.Bounded{ExitCode: 1}, nil
			},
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
	for name, runner := range pinnedCases(gone, int(self)) {
		t.Run(name, func(t *testing.T) {
			reply := ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, PanePID: uint32(gone)}
			_, err := snapshotFromState(t.Context(), binding, reply, runner)
			if want := "Host driver pty: the pane ancestry is unverified."; err == nil || HostErrorText(err) != want {
				t.Fatalf("snapshot error = %v, host text %q; want %q", err, HostErrorText(err), want)
			}
		})
	}
}

// A pane named directly is native resolve (host/pty.rs :491-534): the same
// state and pair conditions, then "the supervisor process is unverified"
// when its start cannot be found. A supervisor that is not the connection's
// peer and a relaunched launcher that has not bound are Go's own refusals,
// with no reason of native's.
func TestDirectPaneEvidenceSaysNativesReasonPerCondition(t *testing.T) {
	self := uint32(os.Getpid())
	ended := &ptyprotocol.Exit{}
	broken := "{not a marker"
	const pane, path = "pty_0123456789abcdef0123456789abcdef", "/fixture/pty/pty_0123456789abcdef0123456789abcdef.sock"
	// ps found none of the asked processes.
	none := causeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{ExitCode: 1}, nil
	})
	failing := causeRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		return ports.Bounded{}, errors.New("fixture: ps failed")
	})
	for _, tc := range []struct {
		name   string
		reply  ptyprotocol.ControlReply
		peer   uint64
		runner causeRunner
		want   string
		bare   bool
	}{
		{name: "not a state reply", reply: ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyCapabilities}, peer: uint64(self), runner: failing,
			want: "Host driver pty: the supervisor did not return state."},
		{name: "a marker that does not parse", reply: ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, Ended: ended, Marker: &broken},
			peer: uint64(self), runner: failing, want: "Host driver pty: the supervisor returned an invalid marker."},
		{name: "the pane's parent cannot be read", reply: ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, PanePID: 2},
			peer: uint64(self), runner: failing, want: "Host driver pty: the pane ancestry is unverified."},
		{name: "the pane's row cannot be read", reply: ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, PanePID: 2},
			peer: uint64(self), runner: none, want: "Host driver pty: the pane ancestry is unverified."},
		{name: "the starts cannot be read", reply: ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, Ended: ended}, peer: uint64(self),
			runner: func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
				return ports.Bounded{}, context.DeadlineExceeded
			},
			want: "External command failed: Timeout"},
		{name: "the supervisor's start is not found", reply: ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, Ended: ended},
			peer: uint64(self), runner: none, want: "Host driver pty: the supervisor process is unverified."},
		{name: "another process answers for the supervisor", reply: ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, Ended: ended},
			peer: 1, runner: none, bare: true},
		{name: "a relaunched launcher that has not bound", reply: ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, Relaunching: true},
			peer: uint64(self), runner: none, bare: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := paneEvidenceFromState(t.Context(), tc.reply, tc.peer, path, pane, tc.runner)
			if !errors.Is(err, ErrTerminalUnverified) {
				t.Fatalf("%v is not the unverified terminal", err)
			}
			var failure *HostFailure
			if tc.bare {
				if errors.As(err, &failure) {
					t.Fatalf("Go's own refusal carries a reason of the host's: %v", err)
				}
				return
			}
			if HostErrorText(err) != tc.want {
				t.Fatalf("host text %q, want %q", HostErrorText(err), tc.want)
			}
		})
	}
	for name, runner := range pinnedCases(2, int(self)) {
		t.Run(name, func(t *testing.T) {
			reply := ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: self, PanePID: 2}
			_, err := paneEvidenceFromState(t.Context(), reply, uint64(self), path, pane, runner)
			if want := "Host driver pty: the pane ancestry is unverified."; HostErrorText(err) != want {
				t.Fatalf("host text %q, want %q", HostErrorText(err), want)
			}
		})
	}
}
