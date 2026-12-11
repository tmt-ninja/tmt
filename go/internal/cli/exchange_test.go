package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

type exchangeReaderFake struct {
	ports.RequestService
	list func(core.XQuery) (core.XPage, error)
	show func(core.IdentityID, core.XDirection, core.RequestID) (core.XDetail, error)
}

func (f exchangeReaderFake) ListX(_ context.Context, query core.XQuery) (core.XPage, error) {
	return f.list(query)
}

func (f exchangeReaderFake) ShowX(_ context.Context, identity core.IdentityID, direction core.XDirection, request core.RequestID) (core.XDetail, error) {
	return f.show(identity, direction, request)
}

func TestExchangeListAndShowProtectContentBoundaries(t *testing.T) {
	t.Setenv(flavor.EnvHome, t.TempDir())
	store, me, other := requestIdentitiesFixture()
	const id = "req_exact"
	message := "☃\n\x00"
	response := ""
	receipt := core.Receipt("v2_fixture")
	bodyBytes, submitted, expires, after := uint64(0), uint64(10), uint64(20), uint64(12)
	item := core.XItem{
		RequestID: id, Recipient: &other.ID, Urgent: true, DigestKind: "review", Mode: "request",
		PreparedAtMs: 7, Delivery: core.AttemptSent, Revision: after, RetentionExpiresAtMs: 30,
		MessageState: core.DeliveryView{State: "answered", Reason: "answered_by_reply", ReasonText: "answered"},
		Final:        core.XFinal{Status: core.FinalRetained, BodyBytes: &bodyBytes, SubmittedAtMs: &submitted, ExpiresAtMs: &expires, Response: &response},
	}
	var showDirection core.XDirection
	service := exchangeReaderFake{
		list: func(q core.XQuery) (core.XPage, error) {
			if want := (core.XQuery{Identity: me.ID, Direction: core.XOutgoing, After: 3, Limit: 1}); q != want {
				t.Fatalf("list query = %+v, want %+v", q, want)
			}
			return core.XPage{Items: []core.XItem{item}, NextAfter: &after}, nil
		},
		show: func(identity core.IdentityID, direction core.XDirection, request core.RequestID) (core.XDetail, error) {
			if identity != me.ID || request != id || direction != showDirection {
				t.Fatalf("show input = %s %v %s", identity, direction, request)
			}
			return core.XDetail{Exchange: item, Prompt: &message, PromptExpiresAtMs: &expires, Receipt: &receipt}, nil
		},
	}
	identity := map[string]any{"id": string(me.ID), "name": "Worker", "canonicalName": "worker", "lifetime": "saved"}
	final := map[string]any{"status": "retained", "submittedAtMs": float64(10), "expiresAtMs": float64(20), "bodyBytes": float64(0)}
	row := map[string]any{
		"requestId": id, "recipientIdentityId": string(other.ID), "preparedAtMs": float64(7),
		"urgent": true, "digestKind": "review", "mode": "request", "delivery": "sent", "revision": float64(12),
		"acknowledged": false, "settled": false, "retentionExpiresAtMs": float64(30), "final": final,
		"messageState": map[string]any{
			"state": "answered", "reason": map[string]any{"code": "answered_by_reply", "text": "answered"},
			"latestMs": nil, "remainingMs": nil, "canSendNow": false,
		},
	}
	app := application{store: store, requests: service}
	assertResponse(t, app, []string{"x", "--identity", "worker", "--after", "3", "--limit", "1", "--json"}, 0, map[string]any{
		"identity": identity, "items": []any{row}, "nextAfter": float64(12),
	})

	detail := maps.Clone(row)
	detailFinal := maps.Clone(final)
	detailFinal["response"] = response
	detail["final"] = detailFinal
	detail["prompt"] = map[string]any{"status": "retained", "message": message, "messageBytes": float64(len(message)), "expiresAtMs": float64(20)}
	want := map[string]any{"identity": identity, "exchange": detail}
	args := []string{"x", "show", id, "--identity", "worker", "--json"}
	assertResponse(t, app, args, 0, want)

	showDirection = core.XIncoming
	detail["reply"] = map[string]any{
		"receipt": string(receipt),
		"command": flavor.Binary + " reply " + id + " --receipt " + string(receipt) + " --message <text>",
	}
	assertResponse(t, app, append(args, "--incoming"), 0, want)
	var stdout, stderr bytes.Buffer
	if status := app.run(t.Context(), []string{"x", "show", id, "--identity", "worker", "--incoming"}, &stdout, &stderr); status != 0 ||
		!strings.HasSuffix(stdout.String(), "hint: "+flavor.Binary+" reply "+id+" --receipt "+string(receipt)+" --message <text>\n") || stderr.Len() != 0 {
		t.Fatalf("human reply command: exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}
}

type exchangeFixtureClock int64

func (c exchangeFixtureClock) NowMs() int64 { return int64(c) }

func TestStoredThreadAndInboxRoomJSONMatchesNative(t *testing.T) {
	t.Run("Go", func(t *testing.T) { checkStoredThreadAndInboxRoomJSON(t, "") })
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		t.Run("native", func(t *testing.T) { checkStoredThreadAndInboxRoomJSON(t, native) })
	}
}

func checkStoredThreadAndInboxRoomJSON(t *testing.T, executable string) {
	t.Helper()
	// Each arm expires the root near the end. Native exchange and inbox
	// reads clear expired prompt bytes, so extending its timestamp would
	// not restore the preview if the next arm reused that database.
	world := t.TempDir()
	env := installProviderFixture(t, world)
	root := storagetest.Seed(t, env["TMT_HOME"])
	setPairedInstallFixtureRoot(env, root.Dir, executable != "")
	for key, value := range env {
		t.Setenv(key, value)
	}
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, recipient, sender := requestIdentitiesFixture()
	sender.Lifetime = core.LifetimeSaved
	now := time.Now().UnixMilli()
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(*sender, uint64(now-1000)); err != nil {
			return err
		}
		return tx.Identities().Insert(*recipient, uint64(now-1000))
	}); err != nil {
		t.Fatal(err)
	}
	const parent = "req_11111111-1111-4111-8111-111111111111"
	const child = "req_11111111-1111-4111-8111-111111111112"
	const room = "33333333-3333-4333-8333-333333333333"
	service := storage.NewRequestService(store, exchangeFixtureClock(now-1000))
	for _, item := range []struct{ id, body string }{
		{parent, "Root preview\nDo not show this line"},
		{child, "Reply body"},
	} {
		_, err := service.Enqueue(t.Context(), core.PrepareRequest{
			RequestID: core.RequestID(item.id), AttemptID: core.AttemptID("a_" + item.id), Kind: core.RequestKindRequest,
			Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender.ID},
			Recipient: &recipient.ID, Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient.ID},
			Message: item.body, ExpiresAtMs: uint64(now + 60_000), RetentionDays: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), "UPDATE request_attempts SET thread_root_request_id=?,room_id=? WHERE request_id=?", parent, room, child); err != nil {
		t.Fatal(err)
	}

	call := func(identity string, args ...string) (doc struct {
		Items    []map[string]json.RawMessage
		Exchange map[string]json.RawMessage
	}) {
		t.Helper()
		args = append(args, "--identity", identity, "--json")
		var out []byte
		if executable == "" {
			var stdout, stderr bytes.Buffer
			app := application{store: store, requests: service}
			if status := app.run(t.Context(), args, &stdout, &stderr); status != 0 || stderr.Len() != 0 {
				t.Fatalf("%v returned %d: %s %s", args, status, &stdout, &stderr)
			}
			out = stdout.Bytes()
		} else {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, executable, args...)
			cmd.Dir = world
			for key, value := range env {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			var err error
			out, err = clitest.Output(cmd)
			if err != nil || stderr.Len() != 0 {
				t.Fatalf("%v: %v, stderr %s", args, err, &stderr)
			}
		}
		if err := json.Unmarshal(out, &doc); err != nil {
			t.Fatalf("%v: %v, stdout %q", args, err, out)
		}
		return doc
	}
	assertMember := func(row map[string]json.RawMessage, name, want string) {
		t.Helper()
		if got := string(row[name]); got != want {
			t.Errorf("%s on request %s = %s, want %s", name, row["requestId"], got, want)
		}
	}
	find := func(items []map[string]json.RawMessage, id string) map[string]json.RawMessage {
		t.Helper()
		for _, row := range items {
			if string(row["requestId"]) == strconv.Quote(id) {
				return row
			}
		}
		t.Fatalf("missing request %s in %v", id, items)
		return nil
	}
	list := call("lead", "x", "ls").Items
	assertMember(find(list, child), "parentRequestId", strconv.Quote(parent))
	assertMember(find(list, child), "thread", "")
	assertMember(find(list, parent), "parentRequestId", "")
	inbox := call("worker", "inbox").Items
	assertMember(find(inbox, child), "roomId", strconv.Quote(room))
	assertMember(find(inbox, parent), "roomId", "")

	for _, row := range []struct {
		expiry int64
		line   string
	}{
		{now + 60_000, "Thread: " + parent + " · \"Root preview\""},
		{now - 1000, "Thread: " + parent},
	} {
		if _, err := db.ExecContext(t.Context(), "UPDATE request_attempts SET message_expires_at_ms=? WHERE request_id=?", row.expiry, parent); err != nil {
			t.Fatal(err)
		}
		got := call("worker", "x", "show", child, "--incoming").Exchange
		assertMember(got, "parentRequestId", strconv.Quote(parent))
		assertMember(got, "thread", `{"line":`+strconv.Quote(row.line)+`}`)
	}
	assertMember(call("worker", "x", "show", parent, "--incoming").Exchange, "thread", "")
}

// Matches exchange.test.ts's native housekeeping tripwire, on a private
// migrated root with no verified caller. Query the old window to distinguish
// an expired projection from physical removal.
func TestExchangeHousekeepingRequiresAdmittedIdentity(t *testing.T) {
	check := func(t *testing.T, native string) {
		world := t.TempDir()
		env := installProviderFixture(t, world)
		state := env["TMT_HOME"]
		if !flavor.NativeCompatible {
			state = filepath.Join(world, "go-state")
			env[flavor.EnvHome] = state
		}
		for key, value := range env {
			t.Setenv(key, value)
		}
		t.Setenv("TMUX", "")
		t.Setenv("TMUX_PANE", "")
		root := storagetest.Seed(t, state)
		store, err := storage.Open(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		_, originator, recipient := requestIdentitiesFixture()
		old := time.Now().Add(-48 * time.Hour).UnixMilli()
		if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
			if err := tx.Identities().Insert(*originator, uint64(old)); err != nil {
				return err
			}
			return tx.Identities().Insert(*recipient, uint64(old))
		}); err != nil {
			t.Fatal(err)
		}
		const requestID core.RequestID = "unread-expired-prompt"
		const body = "private expired prompt"
		writer := storage.NewRequestService(store, exchangeFixtureClock(old))
		_, err = writer.Enqueue(t.Context(), core.PrepareRequest{
			RequestID: requestID, AttemptID: "a_unread_expired_prompt", Kind: core.RequestKindRequest,
			Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &originator.ID},
			Recipient: &recipient.ID, Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient.ID},
			Message: body, ExpiresAtMs: uint64(old + 5000), RetentionDays: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		storedPrompt := func(want bool) {
			t.Helper()
			item, err := store.ReadRequestHistoryDetail(t.Context(), requestID, uint64(old))
			if err != nil || item == nil || (item.Prompt.Message != nil) != want || want && *item.Prompt.Message != body {
				t.Fatalf("historical prompt present = %v, detail = %+v, error = %v", want, item, err)
			}
		}
		call := func(want int, errorCode string, args ...string) {
			t.Helper()
			args = append(args, "--json")
			var stdout, stderr bytes.Buffer
			status := 0
			if native == "" {
				status = systemApplication().run(t.Context(), args, &stdout, &stderr)
			} else {
				ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, native, args...)
				cmd.Dir = world
				cmd.Env = tmuxtest.GuardEnv()
				for key, value := range env {
					cmd.Env = append(cmd.Env, key+"="+value)
				}
				cmd.Stderr = &stderr
				body, err := clitest.Output(cmd)
				if err != nil {
					var exit *exec.ExitError
					if !errors.As(err, &exit) {
						t.Fatal(err)
					}
					status = exit.ExitCode()
				}
				stdout.Write(body)
			}
			if status != want || stderr.Len() != 0 || errorCode != "" && !strings.Contains(stdout.String(), `"code":"`+errorCode+`"`) {
				t.Fatalf("x %v = %d %q %q, want %d %q", args, status, &stdout, &stderr, want, errorCode)
			}
		}

		storedPrompt(true)
		call(1, "IDENTITY_REQUIRED", "x")
		call(1, "IDENTITY_REQUIRED", "x", "show", string(requestID))
		call(1, "IDENTITY_REQUIRED", "x", "ackall")
		storedPrompt(true)
		call(3, "X_NOT_FOUND", "x", "show", "missing", "--identity", string(originator.Name))
		storedPrompt(true)
		call(0, "", "x", "--identity", string(originator.Name))
		storedPrompt(false)
	}
	t.Run("Go", func(t *testing.T) { check(t, "") })
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		t.Run("native", func(t *testing.T) { check(t, native) })
	}
}

func TestExchangeListenInterruptDuringOpen(t *testing.T) {
	const requestID core.RequestID = "req_startup_listener_fixture"
	for _, tc := range []struct {
		name, selector string
		due, openFails bool
		status         int
		code, message  string
	}{
		// Native listen.rs:211–222 and interrupt.rs:123–129 observe SIGINT at the wait.
		{name: "interrupted wait", selector: "worker", status: 1, code: "INTERRUPTED",
			message: "Interrupted while listening for incoming activity."},
		// Native listen.rs:160–165 resolves the selector before observing SIGINT.
		{name: "missing identity", selector: "missing", status: 3, code: "NAME_NOT_FOUND",
			message: "Identity 'missing' was not found."},
		// Native listen.rs:50–62,183–209 returns a due page with exit 0.
		{name: "page already due", selector: "worker", due: true, status: 0},
		// Native listen.rs:149–159 preserves genuine storage errors.
		{name: "genuine open failure", selector: "worker", openFails: true, status: 1, code: "X_ERROR",
			message: "Could not complete the exchange operation."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
			parent, stop := context.WithTimeout(t.Context(), 5*time.Second)
			defer stop()
			deadline, _ := parent.Deadline()
			_, worker, sender := requestIdentitiesFixture()
			if !tc.openFails {
				fixture, err := storage.Open(parent, root)
				if err != nil {
					t.Fatal(err)
				}
				now := time.Now().UnixMilli()
				if err := fixture.Write(parent, func(tx ports.StoreTx) error {
					if err := tx.Identities().Insert(*worker, uint64(now)); err != nil {
						return err
					}
					return tx.Identities().Insert(*sender, uint64(now))
				}); err != nil {
					t.Fatal(errors.Join(err, fixture.Close()))
				}
				if tc.due {
					_, err := storage.NewRequestService(fixture, exchangeFixtureClock(now)).Enqueue(parent, core.PrepareRequest{
						RequestID: requestID, AttemptID: "a_startup_listener_fixture", Kind: core.RequestKindRequest,
						Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender.ID},
						Recipient: &worker.ID, Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &worker.ID},
						Message: "private startup fixture", ExpiresAtMs: uint64(now + 120000), RetentionDays: 1,
					})
					if err != nil {
						t.Fatal(errors.Join(err, fixture.Close()))
					}
				}
				if err := fixture.Close(); err != nil {
					t.Fatal(err)
				}
			}
			var interrupt context.CancelFunc
			notify := func(ctx context.Context) (context.Context, context.CancelFunc) {
				child, cancel := context.WithCancel(ctx)
				interrupt = cancel
				return child, cancel
			}
			open := func(ctx context.Context, root home.Root) (*storage.Storage, error) {
				if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
					t.Fatalf("storage open lost the caller deadline: %v", got)
				}
				// Model SIGINT at the opener barrier, before storage reports its result.
				interrupt()
				if tc.openFails {
					return nil, errors.New("fixture storage error")
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				return storage.Open(ctx, root)
			}
			args := []string{"x", "listen", "--identity", tc.selector}
			if tc.due {
				// A valid positive timeout below half a nanosecond converts to
				// zero in both runtimes, so the first page is due without sleeping.
				args = append(args, "--timeout", "0.0000000001s")
			}
			inv, parseFailure := parse(args)
			if parseFailure != nil {
				t.Fatalf("parse listener arguments: %#v", parseFailure)
			}
			report := (application{}).runRequestWithOpen(parent, resolvedRoot(root), inv, io.Discard, open, notify)
			if tc.due {
				page, ok := report.(listenReport)
				if !ok || page.ExitStatus() != tc.status || page.Reason != "messages" ||
					page.IdentityID != worker.ID || page.NextAfter != nil || len(page.Items) != 1 ||
					page.Items[0].RequestID != requestID || page.Items[0].Acknowledged {
					t.Fatalf("listener result = %#v, want exit 0 and the exact unread request", report)
				}
				return
			}
			failure, ok := report.(*output.Failure)
			if !ok || failure.Code != tc.code || failure.Message != tc.message || failure.ExitStatus() != tc.status {
				t.Fatalf("listener result = %#v, want exit %d %s: %s", report, tc.status, tc.code, tc.message)
			}
		})
	}
}

// listenAfterFirstWatermark gates the fixture action after the real store has
// answered the listener's first read, before the listener can sample again.
type listenAfterFirstWatermark struct {
	*storage.RequestService
	afterRead  func(core.IdentityID, uint64)
	watermarks []uint64
}

func (s *listenAfterFirstWatermark) IncomingXWatermark(ctx context.Context, identity core.IdentityID, room *core.RoomID) (uint64, error) {
	watermark, err := s.RequestService.IncomingXWatermark(ctx, identity, room)
	if err == nil {
		s.watermarks = append(s.watermarks, watermark)
		if len(s.watermarks) == 1 {
			s.afterRead(identity, watermark)
		}
	}
	return watermark, err
}

func TestExchangeListenerActsAfterItsInitialEmptyRead(t *testing.T) {
	for _, scenario := range []string{"late queue", "retired identity"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
			store, err := storage.Open(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})

			_, receiver, sender := requestIdentitiesFixture()
			replacement := *receiver
			replacement.ID = "33333333-0000-4000-8000-000000000000"
			now := time.Now().UnixMilli()
			if err := store.Write(ctx, func(tx ports.StoreTx) error {
				repo := tx.Identities()
				if err := repo.Insert(*receiver, uint64(now)); err != nil {
					return err
				}
				return repo.Insert(*sender, uint64(now))
			}); err != nil {
				t.Fatal(err)
			}
			service := storage.NewRequestService(store, exchangeFixtureClock(now+3))
			const requestID core.RequestID = "req_after_listener_initial_read"
			enqueue := func(id core.IdentityID) {
				t.Helper()
				_, err := service.Enqueue(ctx, core.PrepareRequest{
					RequestID: requestID, AttemptID: "a_after_listener_initial_read", Kind: core.RequestKindRequest,
					Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender.ID},
					Recipient: &id, Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &id},
					Message: "request queued after initial listener read", ExpiresAtMs: uint64(now + 60_000), RetentionDays: 1,
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			gated := &listenAfterFirstWatermark{RequestService: service, afterRead: func(id core.IdentityID, watermark uint64) {
				if id != receiver.ID || watermark != 0 {
					t.Fatalf("initial read = %s at revision %d, want %s with no attention", id, watermark, receiver.ID)
				}
				if scenario == "late queue" {
					enqueue(receiver.ID)
					return
				}
				if err := store.Write(ctx, func(tx ports.StoreTx) error {
					repo := tx.Identities()
					original, err := repo.FindByID(receiver.ID)
					if err != nil {
						return err
					}
					if original == nil {
						return errors.New("original listener identity is missing")
					}
					retired, err := repo.Retire(*original, nil, false, uint64(now+1))
					if err != nil {
						return err
					}
					if !retired {
						return errors.New("original listener identity was not retired")
					}
					return repo.Insert(replacement, uint64(now+2))
				}); err != nil {
					t.Fatal(err)
				}
			}}
			inv, failure := parse([]string{"--json", "x", "listen", "--identity", receiver.CanonicalName,
				"--timeout", "5s", "--debounce", "1ms"})
			if failure != nil {
				t.Fatal(failure)
			}
			var stdout, stderr bytes.Buffer
			listen := func(requests ports.RequestService) int {
				t.Helper()
				stdout.Reset()
				stderr.Reset()
				app := application{store: store, requests: requests}
				report := app.runRequest(ctx, resolvedRoot(root), inv, &stderr)
				status := publish(&stdout, &stderr, report, true)
				if stderr.Len() != 0 {
					t.Fatalf("listener wrote stderr: %q", stderr.String())
				}
				return status
			}
			assertPage := func(status int, id core.IdentityID) {
				t.Helper()
				var page listenReport
				if err := json.Unmarshal(stdout.Bytes(), &page); err != nil || status != 0 || page.Reason != "messages" ||
					page.IdentityID != id || page.NextAfter != nil || len(page.Items) != 1 ||
					page.Items[0].RequestID != requestID || page.Items[0].Revision != 1 ||
					page.Items[0].Kind != "request" || page.Items[0].Acknowledged {
					t.Fatalf("listener exit %d, parse %v, page %s, want only unread %s for %s", status, err, &stdout, requestID, id)
				}
			}
			status := listen(gated)
			if scenario == "late queue" {
				assertPage(status, receiver.ID)
				if len(gated.watermarks) < 2 || !slices.Contains(gated.watermarks[1:], uint64(1)) {
					t.Fatalf("listener never resampled the queued revision: %v", gated.watermarks)
				}
				return
			}

			var retired struct {
				Error struct{ Code, Message string }
			}
			if err := json.Unmarshal(stdout.Bytes(), &retired); err != nil || status != 3 ||
				retired.Error.Code != "IDENTITY_RETIRED" ||
				retired.Error.Message != "The selected identity was retired while listening." ||
				!slices.Equal(gated.watermarks, []uint64{0}) {
				t.Fatalf("retired listener exit %d, parse %v, response %s, watermarks %v", status, err, &stdout, gated.watermarks)
			}
			enqueue(replacement.ID)
			assertPage(listen(service), replacement.ID)
		})
	}
}

// TestExchangeListenerLifecycleMatchesNative observes the owned listener's
// open database after interrupt handling is installed, independent of which
// thread or syscall implements the wait. The listener has no tmux executable.
func TestExchangeListenerLifecycleMatchesNative(t *testing.T) {
	var lsof string
	switch goruntime.GOOS {
	case "linux":
		// The runner can observe its own child through procfs.
	case "darwin":
		var err error
		lsof, err = exec.LookPath("lsof")
		if err != nil {
			t.Fatal("listener readiness requires lsof on macOS")
		}
	default:
		t.Skip("no private descriptor observer on this platform")
	}
	binary := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if binary.err != nil {
		t.Fatal(binary.err)
	}
	for _, arm := range []struct{ name, path string }{
		{"go", binary.path}, {"native", os.Getenv("TMT_GO_PARITY_NATIVE")},
	} {
		if arm.name == "native" && (!flavor.NativeCompatible || arm.path == "") {
			continue
		}
		t.Run(arm.name, func(t *testing.T) {
			for _, scenario := range []string{"late_queue", "interrupt", "retire"} {
				t.Run(scenario, func(t *testing.T) {
					// The retire case's readiness (the listener holds its
					// database open) comes before the listener resolves its
					// name, and nothing it does between the two can be seen
					// from outside: it only reads. A retirement written in
					// that window binds it to the same-named replacement. An
					// attempt whose page positively names the replacement is
					// that race and runs again in a fresh world; a listener
					// that follows the name does so on every attempt.
					const attempts = 3
					var lost []string
					for attempt := 1; attempt <= attempts; attempt++ {
						page := testExchangeListenerLifecycle(t, arm.path, lsof, scenario)
						if page == "" {
							return
						}
						lost = append(lost, page)
						t.Logf("readiness race, attempt %d of %d", attempt, attempts)
					}
					t.Fatalf("the listener held the replacement identity on all %d attempts:\n%s", attempts, strings.Join(lost, "\n"))
				})
			}
		})
	}
}

// testExchangeListenerLifecycle runs one scenario in a fresh world. It
// returns a page only for a retire attempt that lost the readiness race: the
// listener's own answer naming the replacement identity it resolved.
func testExchangeListenerLifecycle(t *testing.T, executable, lsof, scenario string) (lostRace string) {
	t.Helper()
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(world, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	nativeRoot := root.Dir
	if !flavor.NativeCompatible {
		nativeRoot = filepath.Join(world, "native")
	}
	env := []string{"HOME=" + world, "PATH=" + bin, "TMT_HOME=" + nativeRoot, "TMT_GO_HOME=" + root.Dir}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	_, receiver, sender := requestIdentitiesFixture()
	now := time.Now().UnixMilli()
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(*receiver, uint64(now)); err != nil {
			return err
		}
		return tx.Identities().Insert(*sender, uint64(now))
	}); err != nil {
		t.Fatal(err)
	}
	// The same-named identity that takes the retired one's place.
	replacement := *receiver
	replacement.ID = "33333333-0000-4000-8000-000000000000"
	const requestID core.RequestID = "req_listener_fixture"
	writer := storage.NewRequestService(store, exchangeFixtureClock(now))
	queue := func() {
		t.Helper()
		_, err := writer.Enqueue(t.Context(), core.PrepareRequest{
			RequestID: requestID, AttemptID: "a_listener_fixture", Kind: core.RequestKindRequest,
			Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender.ID},
			Recipient: &receiver.ID, Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &receiver.ID},
			Message: "private listener fixture", ExpiresAtMs: uint64(now + 120000), RetentionDays: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scenario == "interrupt" {
		queue()
	}
	cursor, usage, err := store.ReadChangeCursors(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	timeout, debounce := "120s", "120s"
	switch scenario {
	case "late_queue":
		timeout, debounce = "5s", "1ms"
	case "retire":
		// No item waits for the retiring identity, so the debounce never
		// starts and the retirement is answered as with any other value
		// (TestListenDebounceDoesNotStartWithoutAttention; native listen.rs
		// hard_deadline_wins_and_empty_attention_does_not_start_debounce).
		// It lets a listener that resolved the replacement say so below.
		debounce = "1ms"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, executable, "x", "listen", "--identity", receiver.CanonicalName,
		"--timeout", timeout, "--debounce", debounce, "--json")
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = env, world, &stdout, &stderr
	if err := clitest.Start(cmd); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	waitExchangeListenerDatabase(t, ctx, lsof, cmd.Process.Pid, root.Database, world, env, done)
	switch scenario {
	case "late_queue":
		queue()
	case "interrupt":
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
	case "retire":
		if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
			repo := tx.Identities()
			stored, err := repo.FindByID(receiver.ID)
			if err != nil || stored == nil {
				t.Fatalf("read listener identity: %v, %v", stored, err)
			}
			retired, err := repo.Retire(*stored, nil, false, uint64(now+1))
			if err != nil || !retired {
				t.Fatalf("retire listener identity: %t, %v", retired, err)
			}
			return repo.Insert(replacement, uint64(now+2))
		}); err != nil {
			t.Fatal(err)
		}
	}

	deadline := time.NewTimer(2 * time.Second)
	defer deadline.Stop()
	select {
	case <-done:
	case <-deadline.C:
		if scenario != "retire" {
			cancel()
			<-done
			t.Fatalf("listener did not respond to the fixture event within 2 seconds\nstdout: %s\nstderr: %s", &stdout, &stderr)
		}
		// Ask the silent listener which identity it holds: one request for
		// the replacement ends a listener bound to it after its 1 ms
		// debounce, with a page that names it.
		_, err := writer.Enqueue(t.Context(), core.PrepareRequest{
			RequestID: "req_listener_replacement", AttemptID: "a_listener_replacement", Kind: core.RequestKindRequest,
			Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender.ID},
			Recipient: &replacement.ID, Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &replacement.ID},
			Message: "private listener probe", ExpiresAtMs: uint64(now + 120000), RetentionDays: 1,
		})
		if err != nil {
			t.Fatal(err)
		}
		probe := time.NewTimer(time.Second)
		defer probe.Stop()
		answered := true
		select {
		case <-done:
		case <-probe.C:
			answered = false
			cancel()
			<-done
		}
		if !answered {
			t.Fatalf("listener did not answer the retirement within 2 seconds and gave no answer to the probe either\nstdout: %s\nstderr: %s",
				&stdout, &stderr)
		}
		// The listener's own complete answer: exit 0 with a messages page
		// for the replacement and nothing on stderr.
		var page listenReport
		if json.Unmarshal(stdout.Bytes(), &page) == nil && cmd.ProcessState.ExitCode() == 0 && page.Reason == "messages" &&
			page.IdentityID == replacement.ID && stderr.Len() == 0 {
			return stdout.String()
		}
		t.Fatalf("listener did not answer the retirement within 2 seconds and its answer to the probe does not name the replacement (exit %d)\nstdout: %s\nstderr: %s",
			cmd.ProcessState.ExitCode(), &stdout, &stderr)
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected listener stderr: %s", &stderr)
	}
	if scenario == "late_queue" {
		var report listenReport
		if err := json.Unmarshal(stdout.Bytes(), &report); waitErr != nil || err != nil ||
			report.Reason != "messages" || report.IdentityID != receiver.ID || report.NextAfter != nil ||
			len(report.Items) != 1 || report.Items[0].RequestID != requestID || report.Items[0].Revision != 1 ||
			report.Items[0].Kind != "request" || report.Items[0].Acknowledged {
			t.Fatalf("late queue: %v, %v: %s", waitErr, err, &stdout)
		}
		return
	}
	wantStatus, wantCode := 3, "IDENTITY_RETIRED"
	if scenario == "interrupt" {
		wantStatus, wantCode = 1, "INTERRUPTED"
	}
	var result struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil ||
		cmd.ProcessState.ExitCode() != wantStatus || result.Error.Code != wantCode {
		t.Fatalf("listener result: %v, %v: %s, want %d %s", waitErr, err, &stdout, wantStatus, wantCode)
	}
	if scenario == "retire" && result.Error.Message != "The selected identity was retired while listening." {
		t.Fatalf("retirement message: %s", &stdout)
	}
	if scenario == "interrupt" {
		afterCursor, afterUsage, err := store.ReadChangeCursors(t.Context())
		page, readErr := writer.ListX(t.Context(), core.XQuery{Identity: receiver.ID, Direction: core.XIncoming})
		if err != nil || readErr != nil || afterCursor != cursor || afterUsage != usage || len(page.Items) != 1 ||
			page.Items[0].RequestID != requestID || page.Items[0].Revision != 1 || page.Items[0].Acknowledged {
			t.Fatalf("interrupt changed attention: cursors %d/%d to %d/%d, page %+v (%v, %v)",
				cursor, usage, afterCursor, afterUsage, page, err, readErr)
		}
	}
	return ""
}

// TestListenDebounceDoesNotStartWithoutAttention pins what lets the retire
// scenario run with a 1 ms debounce: with no incoming item the debounce
// never starts, so the listener keeps its poll cadence to the hard timeout
// (native listen.rs Timing::step :50-75).
func TestListenDebounceDoesNotStartWithoutAttention(t *testing.T) {
	timing := listenTiming{timeout: 120 * time.Second, debounce: time.Millisecond}
	for _, elapsed := range []time.Duration{0, time.Second, 119 * time.Second} {
		if delay, finished := timing.step(elapsed, 0); finished || delay != 250*time.Millisecond {
			t.Fatalf("step(%v, no attention) = %v, %t; want 250ms and not finished", elapsed, delay, finished)
		}
	}
	// One item does start it.
	if _, finished := timing.step(time.Second, 7); finished {
		t.Fatal("the first sight of an item finished the wait")
	}
	if _, finished := timing.step(time.Second+2*time.Millisecond, 7); !finished {
		t.Fatal("a 1 ms debounce did not finish after the item stayed quiet")
	}
}

func waitExchangeListenerDatabase(t *testing.T, ctx context.Context, lsof string, pid int, database, world string, env []string, done <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		if lsof == "" {
			fd := filepath.Join("/proc", strconv.Itoa(pid), "fd")
			entries, _ := os.ReadDir(fd)
			for _, entry := range entries {
				if name, err := os.Readlink(filepath.Join(fd, entry.Name())); err == nil && name == database {
					return
				}
			}
		} else {
			probe := exec.CommandContext(ctx, lsof, "-nP", "-a", "-p", strconv.Itoa(pid), "-Fn", "--", database)
			probe.Dir, probe.Env = world, env
			out, err := clitest.Output(probe)
			if err == nil && strings.Contains("\n"+string(out), "\nn"+database+"\n") {
				return
			}
		}
		select {
		case <-done:
			t.Fatal("listener exited before opening its private database")
		case <-ctx.Done():
			t.Fatal("listener did not open its private database")
		case <-tick.C:
		}
	}
}

func TestExchangePromptDistinguishesExpiredFromUnavailable(t *testing.T) {
	expires := uint64(24)
	if got := exchangePromptJSON(core.XDetail{PromptExpiresAtMs: &expires}); got.Status != "expired" || got.ExpiresAtMs != &expires || got.Message != nil {
		t.Fatalf("expired prompt = %+v", got)
	}
	if got := exchangePromptJSON(core.XDetail{}); got.Status != "unavailable" || got.ExpiresAtMs != nil {
		t.Fatalf("unavailable prompt = %+v", got)
	}
}

// Native exchange_command/listen.rs uses find_identity_by_id for both participants.
func TestListenNamesExactRetiredParticipant(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	_, me, sender := requestIdentitiesFixture()
	replacement := *sender
	replacement.ID = "33333333-0000-4000-8000-000000000000"
	replacement.Lifetime = core.LifetimeSaved
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		repo := tx.Identities()
		for _, identity := range []*core.Identity{me, sender} {
			if err := repo.Insert(*identity, 1); err != nil {
				return err
			}
		}
		stored, err := repo.FindByID(sender.ID)
		if err != nil || stored == nil {
			t.Fatalf("sender fixture: %+v, %v", stored, err)
		}
		retired, err := repo.Retire(*stored, nil, false, 2)
		if err != nil || !retired {
			t.Fatalf("retire sender: %t, %v", retired, err)
		}
		return repo.Insert(replacement, 3)
	}); err != nil {
		t.Fatal(err)
	}

	missing := core.IdentityID("44444444-0000-4000-8000-000000000000")
	app := application{store: store, requests: exchangeReaderFake{list: func(core.XQuery) (core.XPage, error) {
		return core.XPage{Items: []core.XItem{
			{RequestID: "req_retired", Sender: &sender.ID, Recipient: &me.ID},
			{RequestID: "req_missing", Sender: &missing, Recipient: &me.ID},
		}}, nil
	}}}
	report, ok := app.listenXPage(t.Context(), me, core.XQuery{Identity: me.ID, Direction: core.XIncoming}).(listenReport)
	if !ok || len(report.Items) != 2 {
		t.Fatalf("listen report = %+v", report)
	}
	if got, want := report.Items[0].Sender, (listenParty{sender.ID, sender.Name, sender.CanonicalName, sender.Lifetime}); got == nil || *got != want {
		t.Fatalf("retired sender = %+v, want %+v", got, want)
	}
	if got := report.Items[1].Sender; got == nil || *got != (listenParty{IdentityID: missing}) {
		t.Fatalf("missing sender = %+v, want UUID only", got)
	}
}

func TestListenTimingMatchesNativeTrailingEdgeAndDeadline(t *testing.T) {
	type event struct {
		at       time.Duration
		revision uint64
		finish   bool
	}
	for _, tc := range []struct {
		name   string
		timing listenTiming
		steps  []event
	}{
		{name: "new revisions extend quiet time", timing: listenTiming{timeout: time.Minute, debounce: 10 * time.Second}, steps: []event{{0, 1, false}, {5 * time.Second, 1, false}, {5 * time.Second, 2, false},
			{12 * time.Second, 3, false}, {21 * time.Second, 3, false}, {22 * time.Second, 3, true}}},
		{name: "older revisions do not extend quiet time", timing: listenTiming{timeout: time.Minute, debounce: 10 * time.Second}, steps: []event{{0, 3, false}, {5 * time.Second, 2, false}, {10 * time.Second, 2, true}}},
		{name: "hard deadline wins", timing: listenTiming{timeout: 5 * time.Second, debounce: 10 * time.Second}, steps: []event{{0, 1, false}, {5 * time.Second, 2, true}}},
		{name: "no attention waits for the deadline", timing: listenTiming{timeout: 15 * time.Second, debounce: 10 * time.Second}, steps: []event{{10 * time.Second, 0, false}, {15 * time.Second, 0, true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, step := range tc.steps {
				delay, finished := tc.timing.step(step.at, step.revision)
				if finished != step.finish || !finished && delay != 250*time.Millisecond {
					t.Fatalf("at %s revision %d: wait %s finished=%v, want finished=%v", step.at, step.revision, delay, finished, step.finish)
				}
			}
		})
	}
}
