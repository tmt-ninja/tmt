package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

type immediateNoticeFixture struct {
	ports.RequestService
	ports.RequestNoticeService
	ports.ReplyNoticeBatchStore
	admit  func() core.ReplyNoticeAdmission
	settle func(core.WakeState)
}

func (f immediateNoticeFixture) DivertClaimedHint(context.Context, core.OriginatorHint) (core.ReplyNoticeAdmission, error) {
	return f.admit(), nil
}

func (immediateNoticeFixture) HoldDirectNotice(context.Context, core.DirectNotice) (bool, error) {
	return false, nil
}

func (immediateNoticeFixture) HoldReplyNoticeBatch(context.Context, core.ReplyNoticeBatchID, core.ProcessIncarnation) (bool, error) {
	return false, nil
}

func (immediateNoticeFixture) ReadNoticeContext(context.Context, core.RequestID, bool) (*core.NoticeContext, error) {
	return nil, nil
}

func (f immediateNoticeFixture) SettleHint(_ context.Context, _ core.OriginatorHint, state core.WakeState) error {
	f.settle(state)
	return nil
}

// Native delivery::notify rechecks Digest before input. A possible channel
// handoff must settle uncertain with no host fallback.
func TestNoticeFinalDigestFoldAndChannelOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		outcome   channel.SendOutcome
		held      bool
		want      core.WakeState
		wantSteps []string
	}{
		{"late Digest hold", channel.SendUnsupported, true, core.WakeUnavailable, []string{"admit", "admit"}},
		{"denial", channel.SendDenied, false, core.WakeUnavailable, []string{"admit", "admit", "channel", "settle"}},
		{"unacknowledged", channel.SendUnacknowledged, false, core.WakeUncertain, []string{"admit", "admit", "channel", "settle"}},
		{"unsupported", channel.SendUnsupported, false, core.WakeSent, []string{"admit", "admit", "channel", "paste", "settle"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			identities, originator, _ := requestIdentitiesFixture()
			binding := core.Binding{IdentityID: originator.ID, ID: "binding", PaneID: "%2",
				Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/notice-fixture"},
				Session: core.BindingSessionState{RuntimeState: "unknown"},
			}
			hint := core.OriginatorHint{
				RequestID: "req_11111111-0000-4000-8000-000000000000", OriginatorID: originator.ID,
				Kind: core.HintTimeout, TimeoutMs: 1000,
			}
			wantText := "▚ … recipient · no reply yet · 1s · " + flavor.Binary + " result " + string(hint.RequestID)
			var steps []string
			app := application{
				store: callerTestStore{tx: callerTestTx{
					identityTxFake: identityTxFake{records: identities.records}, bindings: callerBindingRepo{row: binding},
				}},
				requests: immediateNoticeFixture{
					admit: func() core.ReplyNoticeAdmission {
						steps = append(steps, "admit")
						if len(steps) == 2 && tc.held {
							return core.ReplyNoticeHeld
						}
						return core.ReplyNoticeAdmitted
					},
					settle: func(state core.WakeState) {
						steps = append(steps, "settle")
						if state != tc.want {
							t.Fatalf("settled %q, want %q", state, tc.want)
						}
					},
				},
				live: liveTalkHost{
					codexSend: func(_ context.Context, _ home.Root, target delivery.PasteTarget, text string) channel.SendResult {
						steps = append(steps, "channel")
						if target.Binding == nil || target.Binding.ID != binding.ID || text != wantText {
							t.Fatalf("unexpected channel notice %q to %+v", text, target)
						}
						return channel.SendResult{Outcome: tc.outcome}
					},
					deliver: func(_ context.Context, _ home.Root, target delivery.PasteTarget, input ports.DeliveryInput) (talkPaste, error) {
						steps = append(steps, "paste")
						if target.Pane.PaneID != binding.PaneID || input.Text != wantText ||
							strings.Contains(input.Text, "tmt-reply") || input.BeforeSubmit != 500*time.Millisecond {
							t.Fatalf("unexpected guarded input %+v", input)
						}
						return talkPaste{Outcome: ports.DeliveryDelivered}, nil
					},
				},
			}
			if outcome := app.notifyClaimedHint(t.Context(), home.Root{}, &hint, nil); outcome != string(tc.want) ||
				!slices.Equal(steps, tc.wantSteps) {
				t.Fatalf("outcome %q, steps %v, want %q and %v", outcome, steps, tc.want, tc.wantSteps)
			}
		})
	}
}

func TestOnlyGeneratedNoticeLogNamesQualifyForPruning(t *testing.T) {
	const reply = "64d94ad6-3665-4315-b6a6-7553b05c83b0"
	const observer = "req_4322708e-2007-4010-bac4-3c0aeeba5851"
	for _, test := range []struct {
		name     string
		observer bool
		want     bool
	}{
		{reply + ".log", false, true},
		{reply, false, false},
		{reply + ".log.bak", false, false},
		{"../64d94ad6-3665-4315-b6a6-7553b05c83b.log", false, false},
		{"notes.log", false, false},
		{observer + ".log", true, true},
		{"4322708e-2007-4010-bac4-3c0aeeba5851.log", true, false},
		{observer, true, false},
		{"req_../../4322708e-2007-4010-bac4-3c0aeeb.log", true, false},
		{"req_short.log", true, false},
		{"ABCDEF0100-ABCDEF0100-ABCDEF0100-ABC.log", false, true},
	} {
		if got := generatedNoticeLogName(test.name, test.observer); got != test.want {
			t.Errorf("generatedNoticeLogName(%q, %v) = %v, want %v", test.name, test.observer, got, test.want)
		}
	}
}

func TestOfflineObserverStartWarningKeepsCauseAndSeparateHint(t *testing.T) {
	root := home.Root{Dir: filepath.Join(t.TempDir(), "missing")}
	opened, cause := os.OpenRoot(root.Dir)
	if cause == nil {
		opened.Close()
		t.Fatal("expected missing state directory")
	}
	const id = core.RequestID("req_4322708e-2007-4010-bac4-3c0aeeba5851")
	var diagnostics bytes.Buffer
	app := application{requests: immediateNoticeFixture{}, requestDiagnostics: &diagnostics}
	app.scheduleRequestObserver(t.Context(), root, id)
	want := "warning: Timeout notification unavailable (" + cause.Error() + "); the request is retained\n" +
		"hint: do not resend; inspect it with " + flavor.Binary + " result " + string(id) + "\n"
	if diagnostics.String() != want {
		t.Fatalf("diagnostics = %q, want %q", diagnostics.String(), want)
	}
}

type missingObserverPolicy struct{ immediateNoticeFixture }

func (missingObserverPolicy) ReadNotification(context.Context, core.RequestID) (*core.RequestNotification, error) {
	return nil, nil
}

func TestRequestObserverMissingPolicyRefusesBeforePIDAndReady(t *testing.T) {
	var stdout, stderr bytes.Buffer
	app := application{requests: missingObserverPolicy{}}
	err := app.runRequestObserver(t.Context(), home.Root{}, "req_4322708e-2007-4010-bac4-3c0aeeba5851", &stdout, &stderr)
	if err == nil || stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("missing policy: err=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
}

type queuedNoticeFixture struct{ immediateNoticeFixture }

func (queuedNoticeFixture) QueueReplyNotice(context.Context, core.ReplyNoticeQueue) (core.ReplyNoticeBatch, error) {
	return core.ReplyNoticeBatch{Pending: true}, nil
}

func TestReplyNoticeSchedulingFailureKeepsQueuedReply(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	blocked := filepath.Join(dir, "reply-notice-workers")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	identities, originator, _ := requestIdentitiesFixture()
	binding := core.Binding{IdentityID: originator.ID, ID: "4322708e-2007-4010-bac4-3c0aeeba5851",
		PaneID: "%2", Server: core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/notice-fixture"}}
	hint := core.OriginatorHint{
		RequestID: "req_4322708e-2007-4010-bac4-3c0aeeba5851", OriginatorID: originator.ID, Kind: core.HintReply,
	}
	app := application{
		store: callerTestStore{tx: callerTestTx{
			identityTxFake: identityTxFake{records: identities.records}, bindings: callerBindingRepo{row: binding},
		}},
		requests: queuedNoticeFixture{immediateNoticeFixture: immediateNoticeFixture{
			admit: func() core.ReplyNoticeAdmission { return core.ReplyNoticeAdmitted },
		}},
		tmux: func() (tmux.Client, error) { return tmux.Client{}, nil },
	}
	var stderr bytes.Buffer
	if outcome := app.notifyClaimedHint(t.Context(), root, &hint, &stderr); outcome != "queued" {
		t.Fatalf("outcome=%q stderr=%q", outcome, stderr.String())
	}
	wantStart := "warning: Reply notice queued but worker unavailable: "
	wantEnd := "; inspect " + flavor.Binary + " result " + string(hint.RequestID) + "\n"
	if cause, ok := strings.CutPrefix(stderr.String(), wantStart); !ok ||
		!strings.HasSuffix(cause, wantEnd) || strings.TrimSuffix(cause, wantEnd) == "" {
		t.Fatalf("scheduling diagnostic = %q", stderr.String())
	}
}

func TestNoticeWorkerDiagnostics(t *testing.T) {
	const id = "4322708e-2007-4010-bac4-3c0aeeba5851"
	header := fmt.Sprintf("reply_worker_pid=%d\nreply_batch_id=%s\n", os.Getpid(), id)
	tests := []struct {
		name, command          string
		blockOpen              bool
		discardError           error
		wantStatus             int
		wantReady              bool
		wantPrefix, wantSuffix string
	}{
		{"observer missing policy", "__request-observer", false, nil, 1, false,
			"warning: " + flavor.Binary + ": request timeout observer unavailable; inspect the retained request\n", ""},
		{"reply open failure", "__reply-notice-worker", true, nil, 1, false,
			header + "warning: Reply notice worker unavailable: ", "; results remain retrievable\n"},
		{"reply absent batch", "__reply-notice-worker", false, nil, 0, true, header, ""},
		{"reply cleanup failure", "__reply-notice-worker", false, errors.New("fixture discard failure"), 1, true,
			header + "error: Could not write CLI output: fixture discard failure\n", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
			if tc.blockOpen {
				if err := os.Remove(root.Database); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(root.Database, 0700); err != nil {
					t.Fatal(err)
				}
			}
			inv := invocation{path: []string{tc.command}, operands: []string{id, id}}
			if tc.command == "__request-observer" {
				inv.operands = []string{"req_" + id}
			}
			var stdout, stderr bytes.Buffer
			var discarded bool
			app := application{}
			status := app.runNoticeWorkerWith(t.Context(), root, inv, &stdout, &stderr, func() error { return nil },
				func(_ home.Root, path string, _ *os.File) error {
					discarded = true
					if want := filepath.Join("reply-notice-workers", id+".log"); path != want {
						t.Fatalf("log path=%q, want %q", path, want)
					}
					return tc.discardError
				}, time.Hour, func() { t.Error("worker startup limit expired") })
			wantStdout := ""
			if tc.wantReady {
				wantStdout = string([]byte{noticeWorkerReady})
			}
			text := stderr.String()
			matches := text == tc.wantPrefix
			if tc.wantSuffix != "" {
				matches = strings.HasPrefix(text, tc.wantPrefix) && strings.HasSuffix(text, tc.wantSuffix) &&
					len(text) > len(tc.wantPrefix)+len(tc.wantSuffix)
			}
			if status != tc.wantStatus || stdout.String() != wantStdout || discarded != tc.wantReady || !matches {
				t.Fatalf("status=%d stdout=%q stderr=%q discarded=%t", status, stdout.String(), text, discarded)
			}
		})
	}
}

func TestPTYNoticeTargetAndEnrollmentSkipTmux(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir}
	identities, originator, _ := requestIdentitiesFixture()
	makeApp := func(binding core.Binding) application {
		return application{
			store: callerTestStore{tx: callerTestTx{
				identityTxFake: identityTxFake{records: identities.records},
				bindings:       callerBindingRepo{row: binding},
			}},
		}
	}
	ptyBinding := core.Binding{
		IdentityID: originator.ID, ID: "4322708e-2007-4010-bac4-3c0aeeba5851",
		PaneID:  "pty_0123456789abcdef0123456789abcdef",
		Server:  core.ServerEvidence{Host: "pty", Socket: filepath.Join(dir, "pty", "pty_0123456789abcdef0123456789abcdef.sock")},
		Session: core.BindingSessionState{RuntimeState: "running"},
	}
	app := makeApp(ptyBinding)
	target, err := app.noticeTarget(t.Context(), originator.ID, "")
	if err != nil || target.Binding == nil || target.Binding.Server.Host != "pty" {
		t.Fatalf("pty noticeTarget = %+v, %v", target, err)
	}
	if app.noticeChannelOrUnknown(t.Context(), root, target) {
		t.Fatal("pty noticeChannelOrUnknown treated missing tmux as enrolled")
	}
	ended := ptyBinding
	ended.Session.RuntimeState = "ended"
	if got, err := makeApp(ended).noticeTarget(t.Context(), originator.ID, ""); err != nil || got.Binding != nil {
		t.Fatalf("ended pty noticeTarget = %+v, %v", got, err)
	}
	external := ptyBinding
	external.Server.Host = "herdr"
	if got, err := makeApp(external).noticeTarget(t.Context(), originator.ID, ""); err != nil || got.Binding != nil {
		t.Fatalf("external noticeTarget = %+v, %v", got, err)
	}
}

// A worker that never becomes ready ends at its own startup limit; one that
// acknowledged is no longer subject to it.
func TestNoticeWorkerStartupLimit(t *testing.T) {
	const id = "4322708e-2007-4010-bac4-3c0aeeba5851"
	inv := invocation{path: []string{"__request-observer"}, operands: []string{"req_" + id}}
	stuck, expired := make(chan struct{}), make(chan struct{})
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- application{}.runNoticeWorkerWith(t.Context(), home.Root{}, inv, &stdout, &stderr,
			func() error { <-stuck; return errors.New("released") },
			func(home.Root, string, *os.File) error { return nil },
			time.Millisecond, func() { close(expired) })
	}()
	select {
	case <-expired:
	case <-time.After(10 * time.Second):
		t.Error("startup limit did not expire")
	}
	close(stuck)
	<-done

	limit := time.NewTimer(time.Hour)
	ack := noticeStartup{reader: &stdout, limit: limit}
	stdout.Reset()
	if err := acknowledgeNoticeWorker(ack); err != nil || stdout.String() != string([]byte{noticeWorkerReady}) {
		t.Fatalf("acknowledgment %q: %v", stdout.String(), err)
	}
	if limit.Stop() {
		t.Fatal("startup limit still armed after the acknowledgment")
	}
}
