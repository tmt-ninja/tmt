package tmux

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

type runFunc func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (f runFunc) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return f(ctx, spec)
}

func TestDeliverStopsAfterUncertainPasteOrSubmit(t *testing.T) {
	pane := ports.PaneRef{Server: "/tmp/unit-only-socket", PaneID: "%42"}
	unavailable := errors.New("transport unavailable")
	for _, tc := range []struct {
		fail string
		want ports.DeliveryOutcome
		ops  []string
	}{
		// Native tmux/transport.rs send_with_wait: a set-buffer failure falls
		// back to one literal send-keys, then the submit plan runs.
		{"set-buffer", ports.DeliveryDelivered, []string{"set-buffer", "delete-buffer", "send-keys", "send-keys", "send-keys"}},
		{"paste-buffer", ports.DeliveryUncertain, []string{"set-buffer", "paste-buffer", "delete-buffer"}},
		{"send-keys", ports.DeliveryUncertain, []string{"set-buffer", "paste-buffer", "send-keys"}},
	} {
		t.Run(tc.fail, func(t *testing.T) {
			var ops []string
			c := Client{Path: "/unit/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if !slices.Equal(spec.Args[:3], []string{"-u", "-S", pane.Server}) {
					t.Fatalf("unscoped tmux argv: %q", spec.Args)
				}
				args := typedArgs(t, spec.Args)
				op := args[3]
				ops = append(ops, op)
				if (op == "set-buffer" || op == "send-keys" && args[4] == "-l") && args[len(args)-1] != "hello！␛[201~\n" {
					t.Fatalf("paste input = %q", spec.Args)
				}
				if op == tc.fail {
					return ports.Bounded{}, unavailable
				}
				return ports.Bounded{}, nil
			})}
			outcome, err := c.Deliver(t.Context(), pane, ports.DeliveryInput{
				AsWritten: true, Text: "hello!\x1b[201~", Submit: []ports.KeyStep{{Key: "Enter"}, {Key: "Enter"}},
			})
			if outcome != tc.want || errors.Is(err, unavailable) == (tc.want == ports.DeliveryDelivered) || !slices.Equal(ops, tc.ops) {
				t.Fatalf("Deliver = %v, %v, operations %v", outcome, err, ops)
			}
		})
	}
}

func TestDeliverPreSubmitDelay(t *testing.T) {
	pane := ports.PaneRef{Server: "/tmp/unit-only-socket", PaneID: "%42"}
	const delay = 10 * time.Millisecond
	for _, cancelAfterPaste := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		var operations []string
		var pasted time.Time
		client := Client{Path: "/unit/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			operation := typedArgs(t, spec.Args)[3]
			operations = append(operations, operation)
			switch operation {
			case "paste-buffer":
				pasted = time.Now()
				if cancelAfterPaste {
					cancel()
				}
			case "send-keys":
				if pasted.IsZero() || time.Since(pasted) < delay {
					t.Fatal("submit key preceded the configured delay after paste")
				}
			}
			return ports.Bounded{}, nil
		})}
		outcome, err := client.Deliver(ctx, pane, ports.DeliveryInput{AsWritten: true, Text: "hello", BeforeSubmit: delay})
		cancel()
		if cancelAfterPaste {
			if outcome != ports.DeliveryUncertain || !errors.Is(err, context.Canceled) ||
				!slices.Equal(operations, []string{"set-buffer", "paste-buffer"}) {
				t.Fatalf("canceled delivery = %v, %v, operations %v", outcome, err, operations)
			}
		} else if outcome != ports.DeliveryDelivered || err != nil ||
			!slices.Equal(operations, []string{"set-buffer", "paste-buffer", "send-keys"}) {
			t.Fatalf("delayed delivery = %v, %v, operations %v", outcome, err, operations)
		}
	}
}

func TestPrivateSocketCancelBeforeSubmitDoesNotReplay(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	pane := ports.PaneRef{Server: server.Socket, PaneID: strings.TrimSpace(
		server.Run("display-message", "-p", "-t", "=t:", "#{pane_id}"))}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	pasted := make(chan struct{})
	done := make(chan struct{})
	var operations []string
	var outcome ports.DeliveryOutcome
	var sendErr error
	runner := process.Runner{}
	client := Client{Path: path, Process: runFunc(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		got, err := runner.Run(ctx, spec)
		op := typedArgs(t, spec.Args)[3]
		operations = append(operations, op)
		if op == "paste-buffer" && err == nil && got.ExitCode == 0 {
			close(pasted)
		}
		return got, err
	})}
	go func() {
		outcome, sendErr = client.Deliver(ctx, pane, ports.DeliveryInput{AsWritten: true, Text: "do not submit", BeforeSubmit: time.Hour})
		close(done)
	}()
	select {
	case <-pasted:
		cancel()
	case <-done:
		t.Fatalf("paste did not complete: %v, %v", outcome, sendErr)
	case <-time.After(5 * time.Second):
		t.Fatal("private paste did not complete within the test budget")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled delivery did not return within the test budget")
	}
	if outcome != ports.DeliveryUncertain || !errors.Is(sendErr, context.Canceled) ||
		!slices.Equal(operations, []string{"set-buffer", "paste-buffer"}) {
		t.Fatalf("canceled private delivery = %v, %v, operations %v", outcome, sendErr, operations)
	}
}

func TestPrivateSocketLaunchCaptureAndDeliver(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	c := Client{Path: path, Process: process.Runner{}}
	root := t.TempDir()
	dir := filepath.Join(root, "quoted ' \\ \t name")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	physicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(dir, "received")
	// Read two lines: the message from the literal paste, then a literal
	// submit step ended by Enter. Record them separately with echo disabled.
	command := ports.ProcessSpec{
		Path: "/bin/sh",
		Args: []string{"-c", `/bin/stty -echo; printf 'ready\n'; IFS= read -r first; IFS= read -r second; printf '%s|%s|%s|%s\n' "$first" "$second" "$LAUNCH_VALUE" "$TMUX_PANE" > "$1"; exec /bin/sleep 30`, "fixture", artifact},
		Env:  []string{"LAUNCH_VALUE=quote ' ; $(unexpected);", "TMUX_PANE=wrong"},
	}
	pane, err := c.Launch(t.Context(), ports.LaunchSpec{
		Server: server.Socket, Session: "t", Window: "fixture", Dir: dir, Command: command,
	})
	if err != nil {
		t.Fatal(err)
	}
	await(t, func(ctx context.Context) bool {
		screen, err := c.Capture(ctx, pane, ports.CaptureOpts{Escape: true})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(screen.Text, "ready") {
			return false
		}
		if screen.Pane != pane {
			t.Fatalf("fixture screen pane: %+v", screen)
		}
		// Launch can return before the child changes directory or execs.
		// The fixture prints readiness after the shell starts in its cwd.
		panes, err := c.Panes(ctx, server.Socket)
		if err != nil {
			t.Fatal(err)
		}
		index := slices.IndexFunc(panes, func(item ports.PaneEvidence) bool { return item.Pane == pane })
		if index == -1 {
			t.Fatalf("launch pane %v not found in evidence: %+v", pane, panes)
		}
		got := panes[index]
		if got.Session != "t" || got.Window != "1" || got.PaneIndex != "0" || got.PID <= 0 ||
			got.CurrentDir != physicalDir || !got.Active ||
			!slices.Contains([]string{"sh", "dash", "bash"}, got.Command) {
			t.Fatalf("launch evidence after fixture readiness: %+v", got)
		}
		return true
	})
	if outcome, err := c.Deliver(t.Context(), pane, ports.DeliveryInput{
		Text: "literal '! $HOME", Submit: []ports.KeyStep{{Literal: ";"}, {Key: "Enter"}},
	}); err != nil || outcome != ports.DeliveryDelivered {
		t.Fatalf("Deliver = %v, %v", outcome, err)
	}
	await(t, func(context.Context) bool {
		got, err := os.ReadFile(artifact)
		return err == nil && string(got) == "literal '！ $HOME|;|quote ' ; $(unexpected);|"+pane.PaneID+"\n"
	})
	server.Run("new-session", "-d", "-s", "linked")
	server.Run("link-window", "-s", "=t:fixture", "-t", "=linked:1")
	linked, err := c.Panes(t.Context(), server.Socket)
	if err != nil {
		t.Fatal(err)
	}
	if len(linked) != 3 {
		t.Fatalf("linked pane counted more than once: %+v", linked)
	}
}

func TestLaunchCreatesMissingSessionDetachedWithOneWindow(t *testing.T) {
	server := tmuxtest.Start(t)
	path, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	client := Client{Path: path, Process: process.Runner{}}
	first := server.Run("display-message", "-p", "-t", "=t:", "#{pane_id}")
	pane, err := client.Launch(t.Context(), ports.LaunchSpec{
		Server: server.Socket, Session: "t fresh", Window: "agent",
		Command: ports.ProcessSpec{Path: "/bin/sleep", Args: []string{"30"}},
	})
	if err != nil || !validPane(pane.PaneID) || pane.Server != server.Socket {
		t.Fatalf("missing session launch = %+v, %v", pane, err)
	}
	detached := server.Run("display-message", "-p", "-t", pane.PaneID, "#{session_name}:#{window_name}:#{session_attached}")
	if strings.TrimSpace(detached) != "t fresh:agent:0" {
		t.Fatalf("new session is not exact and detached: %q", detached)
	}
	windows := server.Run("list-windows", "-t", "=t fresh:", "-F", "#{pane_id}")
	if strings.TrimSpace(windows) != pane.PaneID {
		t.Fatalf("new session must contain only the command window: %q", windows)
	}
	if start := server.Run("display-message", "-p", "-t", pane.PaneID, "#{pane_start_command}"); !strings.Contains(start, "/bin/sleep") {
		t.Fatalf("new session started the wrong command: %q", start)
	}
	if current := server.Run("display-message", "-p", "-t", "=t:", "#{pane_id}"); current != first {
		t.Fatalf("existing session changed: %q -> %q", first, current)
	}
}

func TestLaunchDoesNotRetryAfterProbeOrCommandFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		probe    ports.Bounded
		probeErr error
		want     []string
	}{
		{"failed probe", ports.Bounded{}, context.DeadlineExceeded, []string{"has-session"}},
		{"incomplete probe", ports.Bounded{ExitCode: 1, Truncated: true}, nil, []string{"has-session"}},
		{"existing session", ports.Bounded{}, nil, []string{"has-session", "new-window"}},
		{"missing session", ports.Bounded{ExitCode: 1}, nil, []string{"has-session", "new-session"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "fixture.sock")
			var calls []string
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Args[2] != socket {
					t.Fatalf("launch changed sockets: %q", spec.Args)
				}
				calls = append(calls, spec.Args[3])
				if len(calls) == 1 {
					return tc.probe, tc.probeErr
				}
				return ports.Bounded{}, context.DeadlineExceeded
			})}
			_, err := client.Launch(t.Context(), ports.LaunchSpec{
				Server: socket, Session: "exact", Command: ports.ProcessSpec{Path: "/bin/true"},
			})
			if err == nil || !slices.Equal(calls, tc.want) {
				t.Fatalf("launch attempts = %v, error = %v, want %v", calls, err, tc.want)
			}
			for _, invalid := range []ports.LaunchSpec{
				{Server: socket, Command: ports.ProcessSpec{Path: "/bin/true"}},
				{Server: socket, Session: "exact"},
			} {
				calls = nil
				_, err = client.Launch(t.Context(), invalid)
				if err == nil || len(calls) != 0 {
					t.Fatalf("invalid launch touched tmux: %v, %v", calls, err)
				}
			}
		})
	}
}

func TestPanesKeepsAttachedLinkedRowLocationTogether(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "fixture.sock")
	row := func(session, window, attached, index string) string {
		return strings.Join([]string{socket, "%7", session, window, "sh", "42", "/cwd", "1", attached, index}, "\t") + "\n"
	}
	for _, tc := range []struct{ index, want string }{{"7", "7"}, {"unknown", ""}} {
		t.Run(tc.index, func(t *testing.T) {
			calls := 0
			client := Client{Path: "/fixture/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if len(spec.Args) != 7 || spec.Args[3] != "list-panes" || !strings.Contains(spec.Args[6], "#{pane_index}") {
					t.Fatalf("pane inventory args = %q", spec.Args)
				}
				return ports.Bounded{Stdout: []byte(row("detached", "1", "0", "2") + row("attached", "4", "1", tc.index))}, nil
			})}
			panes, err := client.Panes(t.Context(), socket)
			if err != nil || calls != 1 || len(panes) != 1 || panes[0].Session != "attached" ||
				panes[0].Window != "4" || panes[0].PaneIndex != tc.want {
				t.Fatalf("attached row location = %+v, %v (%d reads)", panes, err, calls)
			}
		})
	}
}

func await(t *testing.T, ready func(context.Context) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for !ready(ctx) {
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal("private tmux fixture did not reach readiness")
		}
	}
}
func TestDeliverUsesNativeEnterAndFencesOtherKeys(t *testing.T) {
	pane := ports.PaneRef{Server: "/tmp/private-submit.sock", PaneID: "%1"}
	var calls [][]string
	var buffer string
	c := Client{Path: "/usr/bin/tmux", Process: runFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
		calls = append(calls, typedArgs(t, spec.Args))
		if spec.Args[3] == "set-buffer" {
			if spec.Args[len(spec.Args)-1] != "literal text\n" {
				t.Fatalf("buffer payload = %q", spec.Args)
			}
			buffer = spec.Args[5]
			if buffer == "" {
				t.Fatal("missing owned buffer")
			}
		}
		return ports.Bounded{}, nil
	})}
	outcome, err := c.Deliver(t.Context(), pane, ports.DeliveryInput{AsWritten: true, Text: "literal text", Submit: []ports.KeyStep{
		{Key: "Enter"}, {Key: "C-m"}, {Literal: "-text"},
	}})
	want := [][]string{
		{"-u", "-S", pane.Server, "set-buffer", "-b", buffer, "--", "literal text\n"},
		{"-u", "-S", pane.Server, "paste-buffer", "-b", buffer, "-d", "-t", pane.PaneID, "-p"},
		{"-u", "-S", pane.Server, "send-keys", "-t", pane.PaneID, "Enter"},
		{"-u", "-S", pane.Server, "send-keys", "-t", pane.PaneID, "--", "C-m"},
		{"-u", "-S", pane.Server, "send-keys", "-t", pane.PaneID, "-l", "--", "-text"},
	}
	if outcome != ports.DeliveryDelivered || err != nil ||
		!slices.EqualFunc(calls, want, slices.Equal[[]string]) {
		t.Fatalf("delivery = %v, %v\n calls %q\n want %q", outcome, err, calls, want)
	}
}

type turnQuestion struct{ reads, openAt int }

func (q *turnQuestion) MemberQuestion(context.Context, core.IdentityID) (ports.MemberInput, error) {
	q.reads++ // Two reads per input step, one on each side of capture.
	return ports.MemberInput{Question: q.reads >= 2*q.openAt, Driver: core.DriverCodex}, nil
}

func TestMemberQuestionAtEachInputStep(t *testing.T) {
	for _, literal := range []bool{false, true} {
		for _, at := range []int{1, 2, 3} {
			q := &turnQuestion{openAt: at}
			if literal {
				q.openAt = 4
			}
			var writes int
			var screens int
			c := Client{Path: "/unit/tmux", Process: runFunc(func(_ context.Context, s ports.ProcessSpec) (ports.Bounded, error) {
				args := typedArgs(t, s.Args)
				switch args[3] {
				case "capture-pane":
					screens++
					if literal && screens == at {
						return ports.Bounded{Stdout: []byte(" Would you like to run the following command?")}, nil
					}
					return ports.Bounded{Stdout: []byte("unknown screen")}, nil
				case "set-buffer":
					if literal {
						return ports.Bounded{}, errors.New("no buffer")
					}
				case "paste-buffer", "send-keys":
					writes++
				}
				return ports.Bounded{}, nil
			})}
			ctx := delivery.ForMember(t.Context(), q, "member")
			got, err := c.Deliver(ctx, ports.PaneRef{Server: "/tmp/unit-only-socket", PaneID: "%42"}, ports.DeliveryInput{AsWritten: true, Text: "one"})
			want := []ports.DeliveryOutcome{ports.DeliveryNotStarted, ports.DeliveryUncertain, ports.DeliveryDelivered}[at-1]
			if got != want || screens != min(at, 2) || writes != at-1 || errors.Is(err, delivery.ErrMemberQuestion) != (at < 3) {
				t.Fatalf("literal=%v open=%d: %v %v writes=%d", literal, at, got, err, writes)
			}
		}
	}
}
