//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestSendNowUncertainPasteIsNeverRepeated(t *testing.T) {
	server := tmuxtest.Start(t)
	pane := strings.TrimSpace(server.Run("display-message", "-p", "#{pane_id}"))
	server.Run("set-option", "-w", "-t", pane, "pane-border-status", "top")
	pid := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane, "#{pid}"))
	world := t.TempDir()
	t.Setenv("HOME", world)
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	t.Setenv(home.EnvHome, root.Dir)
	t.Setenv("TMUX", server.Socket+","+pid+",0")
	t.Setenv("TMUX_PANE", pane)
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	app := systemApplication()
	app.store = store
	app.requests = storage.NewRequestService(store, wallClock{})
	var pasted []ports.DeliveryInput
	app.live = liveTalkHost{
		driver: func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (ports.Driver, error) {
			return codex.Driver{}, nil
		},
		capture: func(_ context.Context, target ports.PaneRef, _ ports.CaptureOpts) (ports.Screen, error) {
			return ports.Screen{Pane: target, Text: "› Ask Codex to do anything\n← for agents · ? for shortcuts"}, nil
		},
		deliver: func(_ context.Context, found home.Root, target delivery.PasteTarget, input ports.DeliveryInput) (talkPaste, error) {
			if found.Dir != root.Dir || target.Pane != (ports.PaneRef{Server: server.Socket, PaneID: pane}) || target.Binding == nil ||
				target.Binding.IdentityID != target.Identity.ID || target.Identity.Name != "Worker" {
				t.Fatalf("send-now attempted the wrong endpoint: %+v", target)
			}
			pasted = append(pasted, input)
			if len(pasted) == 1 {
				return talkPaste{Outcome: ports.DeliveryNotStarted}, context.Canceled
			}
			return talkPaste{Outcome: ports.DeliveryUncertain}, context.Canceled
		},
	}
	run := func(status int, args ...string) []byte {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if got := app.run(t.Context(), append(args, "--json"), &stdout, &stderr); got != status || stderr.Len() != 0 {
			t.Fatalf("%q exit %d: stdout %q stderr %q", args, got, &stdout, &stderr)
		}
		return stdout.Bytes()
	}
	for _, name := range []string{"Sender", "Worker", "Other"} {
		run(0, "identity", "create", name)
	}
	run(0, "config", "set", "--global", "pasteEnterDelayMs", "32")
	const message = "verify café ; literal"
	var queued struct{ RequestID core.RequestID }
	if err := json.Unmarshal(run(0, "talk", "Worker", message, "--identity", "Sender", "--detach"), &queued); err != nil || queued.RequestID == "" {
		t.Fatalf("queued = %+v, %v", queued, err)
	}
	// Past the hour of an ordinary wake: the text must still reach the pane.
	app.requests = storage.NewRequestService(store, laterClock{2 * core.RequestMinExpiryMs})
	checkError := func(raw []byte, code string) {
		t.Helper()
		var report struct{ Error struct{ Code string } }
		if err := json.Unmarshal(raw, &report); err != nil || report.Error.Code != code {
			t.Fatalf("send-now expected %s, got %s (%v)", code, raw, err)
		}
	}
	checkError(run(1, "send-now", string(queued.RequestID), "--identity", "Other"), "SEND_NOW_NOT_ALLOWED")
	run(0, "name", "Worker", "--save")
	checkError(run(1, "send-now", string(queued.RequestID)[:13], "--identity", "Sender"), "SEND_NOW_UNREACHABLE")
	if len(pasted) != 1 {
		t.Fatalf("definitely-unsent wake was automatically replayed: %d calls", len(pasted))
	}
	checkError(run(1, "send-now", string(queued.RequestID), "--identity", "Sender"), "DELIVERY_UNCERTAIN")
	checkError(run(1, "send-now", string(queued.RequestID), "--identity", "Sender"), "SEND_NOW_UNCONFIRMED")
	if len(pasted) != 2 {
		t.Fatalf("unexpected attempt after the uncertain wake: %d calls", len(pasted))
	}
	input := pasted[0]
	requestLine := fmt.Sprintf(flavor.Binary+" reply %s --receipt ", queued.RequestID)
	if pasted[1].Text != input.Text || pasted[1].BeforeSubmit != input.BeforeSubmit ||
		input.BeforeSubmit != 32*time.Millisecond || !strings.HasPrefix(input.Text, message+"\n\n") ||
		!strings.Contains(input.Text, `<tmt-reply from="Sender">`) || !strings.Contains(input.Text, requestLine) {
		t.Fatalf("send-now lost the original frame or configured delay: %d ms", input.BeforeSubmit.Milliseconds())
	}
}

func TestSendNowRegistersInterruptOnlyAfterStorageOpen(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		openFails  bool
		status     int
	}{
		{name: "interrupt during open", code: "SEND_NOW_NOT_FOUND", status: 3},
		{name: "genuine open failure", code: "SEND_NOW_ERROR", openFails: true, status: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			root := seedTalkInterruptStore(t, ctx, t.TempDir())
			inv, failure := parse([]string{"send-now", "missing", "--identity", "lead", "--json"})
			if failure != nil {
				t.Fatalf("parse: %#v", failure)
			}
			var interrupt context.CancelFunc
			var opened, armedBeforeOpen, stopped bool
			notify := func(parent context.Context) (context.Context, context.CancelFunc) {
				armedBeforeOpen = !opened
				child, stop := context.WithCancel(parent)
				interrupt = stop
				return child, func() {
					stopped = true
					stop()
				}
			}
			open := func(openCtx context.Context, root home.Root) (*storage.Storage, error) {
				want, _ := ctx.Deadline()
				if got, ok := openCtx.Deadline(); !ok || !got.Equal(want) {
					t.Fatalf("Open deadline = %v, want %v", got, want)
				}
				// Model SIGINT reaching a registered handler while SQLite opens.
				// The hosted pair verifies its default OS disposition without one.
				if interrupt != nil {
					interrupt()
				}
				if tc.openFails {
					return nil, errors.New("fixture storage error")
				}
				if err := openCtx.Err(); err != nil {
					return nil, err
				}
				store, err := storage.Open(openCtx, root)
				opened = err == nil
				return store, err
			}
			report := (application{}).runRequestWithOpen(ctx, resolvedRoot(root), inv, io.Discard, open, notify)
			got, ok := report.(*output.Failure)
			if !ok || got.Code != tc.code || got.ExitStatus() != tc.status {
				t.Errorf("result = %#v, want %s (exit %d)", report, tc.code, tc.status)
			}
			if armedBeforeOpen || (interrupt != nil) == tc.openFails || stopped == tc.openFails {
				t.Errorf("notifier armed before Open = %t, armed = %t, stopped = %t, Open failed = %t",
					armedBeforeOpen, interrupt != nil, stopped, tc.openFails)
			}
			assertTalkInterruptRows(t, root, 0)
		})
	}
}

func TestSendNowStartupSIGINTMatchesNative(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux process descriptor observation")
	}
	goCLI := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if goCLI.err != nil {
		t.Fatal(goCLI.err)
	}
	run := func(t *testing.T, binary string) {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		world := t.TempDir()
		root := seedTalkInterruptStore(t, ctx, world)
		const id core.RequestID = "req_313af9b2-81c9-4fe9-af9a-f9ad56524e6f"
		store, err := storage.Open(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		_, recipient, sender := requestIdentitiesFixture()
		_, err = storage.NewRequestService(store, wallClock{}).Enqueue(ctx, core.PrepareRequest{
			RequestID: id, AttemptID: "a_send_now_startup_fixture",
			Kind: core.RequestKindRequest, Origin: core.RequestOriginPerson,
			Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender.ID},
			Recipient:  &recipient.ID, Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient.ID},
			Message: "private startup fixture", ExpiresAtMs: uint64(time.Now().Add(time.Minute).UnixMilli()),
			RetentionDays: 1, DeliveryPolicy: &core.RequestDeliveryPolicy{
				Kind: core.DigestKindFyi, Automatic: true, Mode: core.RequestDeliveryRequest,
			},
		})
		if err := errors.Join(err, store.Close()); err != nil {
			t.Fatal(err)
		}
		before := readSendNowStartupState(t, ctx, root, id)
		args := []string{"send-now", string(id), "--identity", "lead", "--json"}
		exit, stdout, stderr := interruptDuringRequestOpen(t, ctx, world, root, binary, args, false)
		assertDefaultStartupSIGINT(t, exit, stdout, stderr)
		if got := readSendNowStartupState(t, ctx, root, id); got != before {
			t.Fatalf("request or wake state changed: %+v, want %+v", got, before)
		}
		assertTalkInterruptRows(t, root, 1)
	}
	t.Run("go", func(t *testing.T) { run(t, goCLI.path) })
}

type sendNowStartupState struct {
	wakeState        string
	receiptDeadline  sql.NullInt64
	urgent           bool
	cursor, captures int64
}

func readSendNowStartupState(t *testing.T, ctx context.Context, root home.Root, id core.RequestID) sendNowStartupState {
	t.Helper()
	db, err := sql.Open("sqlite", storagetest.ReadOnlyOracleDSN(root.Database))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var state sendNowStartupState
	err = db.QueryRowContext(ctx, `SELECT a.wake_state, a.receipt_deadline_ms, p.urgent,
		(SELECT value FROM change_cursor WHERE id=1),
		(SELECT count(*) FROM request_passthrough) + (SELECT count(*) FROM capture_batches)
		FROM request_attempts a JOIN request_delivery_policies p ON p.request_id=a.request_id
		WHERE a.request_id=?`, id).Scan(&state.wakeState, &state.receiptDeadline, &state.urgent, &state.cursor, &state.captures)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// Native send_now.rs:52–66 reports any transport failure as uncertain,
// while delivery.rs:89–95 settles a prepare-stage failure as unavailable.
func TestSendNowSeparatesRefusalFromTransportFailure(t *testing.T) {
	const id core.RequestID = "req_313af9b2-81c9-4fe9-af9a-f9ad56524e6f"
	for _, tc := range []struct {
		name    string
		outcome ports.DeliveryOutcome
		err     error
		code    string
		wake    core.WakeState
	}{
		{"endpoint observation failed", ports.DeliveryNotStarted, context.DeadlineExceeded, "SEND_NOW_UNREACHABLE", core.WakeUnavailable},
		{"transport preparation failed", ports.DeliveryNotStarted, delivery.AtStage(delivery.StagePrepare, context.DeadlineExceeded), "DELIVERY_UNCERTAIN", core.WakeUnavailable},
		{"transport paste failed", ports.DeliveryUncertain, delivery.AtStage(delivery.StagePaste, context.DeadlineExceeded), "DELIVERY_UNCERTAIN", core.WakeUncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			report, wake := sendNowDeliveryResult(id, tc.outcome, tc.err)
			got, ok := report.(*output.Failure)
			want := sendNowUntyped(id, tc.code)
			if !ok || got.Code != want.Code || got.Message != want.Message || got.Suggestion != want.Suggestion ||
				got.Status != 1 || wake != tc.wake {
				t.Fatalf("failure=%+v wake=%s; want %+v, %s", got, wake, want, tc.wake)
			}
		})
	}
}

func TestSendNowReportsNativeOutput(t *testing.T) {
	const request core.RequestID = "req_313af9b2-81c9-4fe9-af9a-f9ad56524e6f"
	for _, fixture := range []struct {
		json          bool
		status, state string
		want          string
	}{
		{true, "already", "delivered", `{"status":"already","requestId":"` + string(request) + `","state":"delivered"}` + "\n"},
		{true, "sent", "delivered", `{"status":"sent","requestId":"` + string(request) + `","state":"delivered"}` + "\n"},
		{false, "already", "delivered", "✓ It already reached the agent, or is on its way; it was not sent again\n"},
		{false, "sent", "delivered", "✓ Sent now\n"},
	} {
		var stdout, stderr bytes.Buffer
		report := sendNowReport{Status: fixture.status, RequestID: request, State: fixture.state}
		if status := publish(&stdout, &stderr, report, fixture.json); status != 0 || stdout.String() != fixture.want || stderr.Len() != 0 {
			t.Fatalf("send-now %s: exit %d stdout %q stderr %q", fixture.status, status, &stdout, &stderr)
		}
	}
	for _, fixture := range []struct{ code, message, suggestion string }{
		{"MEMBER_PAUSED", "Could not send now. The member is paused.", "Let it go on with " + flavor.Binary + " resume -- <name>, or on the board with Resume in its terminal. Then retry '" + flavor.Binary + " send-now " + string(request) + "'."},
		{"MEMBER_ENDED", "Could not send now. The member's agent has ended.", "Start it again with " + flavor.Binary + " resume -- <name>, or with Resume on the board. Then retry '" + flavor.Binary + " send-now " + string(request) + "'."},
		{"SEND_NOW_UNREACHABLE", "Could not send now: the agent could not be reached", "Nothing was typed; retry '" + flavor.Binary + " send-now " + string(request) + "' after it continues."},
		{"DELIVERY_UNCERTAIN", "It may have been sent. Delivery is not confirmed, so do not send it again.", "Inspect with '" + flavor.Binary + " result " + string(request) + "'."},
	} {
		failure := sendNowUntyped(request, fixture.code)
		if failure.Code != fixture.code || failure.Message != fixture.message || failure.Suggestion != fixture.suggestion || failure.Status != 1 {
			t.Fatalf("send-now failure: %+v", failure)
		}
	}
}
