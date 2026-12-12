package cli

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func hookFlushFixture(t *testing.T) (home.Root, *storage.HookQueue) {
	t.Helper()
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	queue, err := storage.OpenHookQueue(t.Context(), root, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = queue.Close() })
	return root, queue
}

func hookFlushTestEvent() core.HookCaptureEvent {
	const identity = "45b3c40b-195f-4800-91d0-1e04045ffc32"
	return core.HookCaptureEvent{
		Version: 1,
		ID:      core.HookEventID(talkUUID()),
		Capture: &core.HookPendingCapture{
			Identity: identity, Binding: "stub-binding", BindingFingerprint: strings.Repeat("a", 64),
			Provider: "claude", Session: "stub-session", PID: 1, Start: "stub-incarnation",
			NowMs: 1, Admitted: core.HookCaptureNotApplicable,
		},
	}
}

func enqueueHookFlushTestEvent(t *testing.T, queue *storage.HookQueue, event core.HookCaptureEvent) {
	t.Helper()
	if publication, err := queue.Enqueue(t.Context(), event); err != nil || publication.Status != core.HookPublicationQueued {
		t.Fatalf("enqueue = %+v, %v", publication, err)
	}
}

func TestAgyPendingFinalID(t *testing.T) {
	const original core.HookEventID = "12345678-9abc-4def-8fed-cba987654321"
	for _, want := range []agyFinalAnchor{{0, 101}, {40, 1700}, {999999, 1800}} {
		id, ok := agyFinalID(original, &want)
		if ok == nil || !core.ValidUUID(string(id)) || id[14] != '8' || id[12] != original[12] || id[19:] != original[19:] {
			t.Fatalf("bad marker %q", id)
		}
		if want.step == 40 && id != "a6790100-028c-86a4-8fed-cba987654321" {
			t.Fatalf("wire layout %s", id)
		}
		if round, got := agyFinalID(id, nil); round != id || got == nil || *got != want {
			t.Fatalf("decode %s = %+v", id, got)
		}
	}
	for _, id := range []core.HookEventID{original, "", "a6790100-028c-46a4-8fed-cba987654321", "a6790200-028c-86a4-8fed-cba987654321", "a6790100-028c-86a4-cfed-cba987654321", "a67901f4-240c-86a4-8fed-cba987654321", "a6790100-028c-8064-8fed-cba987654321", "a6790100-028c-8709-8fed-cba987654321", "a6790100-028c-86a4-8fed-cba98765432z"} {
		if _, got := agyFinalID(id, nil); got != nil {
			t.Fatalf("accepted foreign marker %q", id)
		}
	}
}

func TestLegacyAgyStopQueuePayload(t *testing.T) {
	// Freeze the event from before pending-final support, including a nil
	// response with usage enabled. It must not schedule a transcript read.
	const payload = `{"version":1,"id":"11111111-1111-4111-8111-111111111111",
	"capture":{"identity":"22222222-2222-4222-8222-222222222222","binding":"fixture",
	"binding_fingerprint":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	"batch":"33333333-3333-4333-8333-333333333333","provisional":false,"provider":"agy",
	"session":"fixture-session","pid":1,"start":"fixture-start","turn":null,"continuation":false,
	"model":null,"interrupted":false,"response":null,"now_ms":1,"admitted":"committed"},
	"diagnostic_fence":null,"follow_up":{"usage":true,"transcript":null,"learning":null}}`
	var event core.HookCaptureEvent
	if err := json.Unmarshal([]byte(payload), &event, json.RejectUnknownMembers(true)); err != nil || !event.Valid() {
		t.Fatalf("legacy Stop: %+v %v", event, err)
	}
	root, queue := hookFlushFixture(t)
	enqueueHookFlushTestEvent(t, queue, event)
	var calls int
	err := (application{}).drainHookCaptures(t.Context(), root, nil, hookDrainReserve, func(_ context.Context, got core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
		calls++
		if got.ID != event.ID || got.Capture == nil || got.Capture.Response != nil || got.Capture.Admitted != core.HookCaptureCommitted || !got.FollowUp.Usage {
			t.Fatalf("legacy Stop changed: %+v", got)
		}
		return core.HookCaptureReceipt{EventID: got.ID}, nil
	})
	if err != nil || calls != 1 {
		t.Fatalf("legacy Stop committed %d times: %v", calls, err)
	}
}

func TestHookFlusherResumesCommittedReceiptAndReleasesEmptyClaim(t *testing.T) {
	root, queue := hookFlushFixture(t)
	ctx := t.Context()
	event := hookFlushTestEvent()
	enqueueHookFlushTestEvent(t, queue, event)
	store, err := storage.OpenHookFlusher(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	before, err := store.CommitCapture(ctx, event)
	if err != nil || before.Outcome != core.HookCaptureRetiredIdentity {
		t.Fatalf("first receipt = %+v, %v", before, err)
	}
	if err := queue.MarkCommitted(ctx, event.ID); err != nil {
		t.Fatal(err)
	}
	first, acquired, err := queue.TryClaim(ctx)
	if err != nil || !acquired {
		t.Fatalf("first claim = %t, %v", acquired, err)
	}
	defer first.Close()
	if err := runHookFlushDatabase(ctx, root); err != nil {
		t.Fatal(err)
	}
	if entry, err := queue.Next(ctx); err != nil || entry == nil || !entry.Committed {
		t.Fatalf("contender consumed the committed row: %+v, %v", entry, err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	claim, acquired, err := queue.TryClaim(ctx)
	if err != nil || !acquired {
		t.Fatalf("claim = %t, %v", acquired, err)
	}
	defer claim.Close()
	if err := flushClaimedHookQueue(ctx, root, queue, claim, store, nil); err != nil {
		t.Fatal(err)
	}
	if entry, err := queue.Next(ctx); err != nil || entry != nil {
		t.Fatalf("queue after recovery = %+v, %v", entry, err)
	}
	// The claim is already released even though its caller has not closed it.
	next, acquired, err := queue.TryClaim(ctx)
	if err != nil || !acquired {
		t.Fatalf("empty handoff retained its claim: %t, %v", acquired, err)
	}
	defer next.Close()
	after, err := store.CommitCapture(ctx, event)
	if err != nil || after.Outcome != before.Outcome || after.CommittedAtMs != before.CommittedAtMs {
		t.Fatalf("receipt changed across recovery: before %+v, after %+v, %v", before, after, err)
	}
}

func TestHookFlusherLeavesUnsupportedFollowUpsQueued(t *testing.T) {
	for _, name := range []string{"usage", "usage_with_learning"} {
		t.Run(name, func(t *testing.T) {
			root, queue := hookFlushFixture(t)
			event := hookFlushTestEvent()
			event.FollowUp.Usage = true
			event.Capture.Provider = "unported-provider"
			if name == "usage_with_learning" {
				event.FollowUp.Learning = &core.HookCaptureLearning{
					Provider: "claude",
					Launch: core.HookCaptureLaunch{
						IdentityID: "45b3c40b-195f-4800-91d0-1e04045ffc32",
						BindingID:  "ba7df390-63bb-41b5-ad6f-25f403780080",
						OwnerPID:   1,
						OwnerStart: "stub-incarnation",
					},
				}
			}
			enqueueHookFlushTestEvent(t, queue, event)
			for range 2 {
				if err := runHookFlushDatabase(t.Context(), root); !errors.Is(err, errHookFlushUsage) {
					t.Fatalf("flush = %v, want %v", err, errHookFlushUsage)
				}
				entry, err := queue.Next(t.Context())
				if err != nil || entry == nil || entry.Event.ID != event.ID || !entry.Event.FollowUp.Usage ||
					(entry.Event.FollowUp.Learning != nil) != (event.FollowUp.Learning != nil) {
					t.Fatalf("unsupported row was removed or altered: %+v, %v", entry, err)
				}
			}
		})
	}
}

func TestHookFlushDispatchReadiesBeforeStorageAndRejectsInvalidLogID(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	world := t.TempDir()
	binary := filepath.Join(world, "tmt")
	if output, err := privateFixtureBuild(ctx, binary, "../../cmd/tmt").CombinedOutput(); err != nil {
		t.Fatalf("build private CLI: %v, %s", err, output)
	}
	rootDir := filepath.Join(world, "absent")
	run := func(id string) (string, error) {
		command := exec.CommandContext(ctx, binary, "__flush", id)
		command.Env = invoke.OverlayEnv(tmuxtest.Env(), []string{"PATH=" + clitest.ToolPath, "HOME=" + world, "XDG_CONFIG_HOME=" + filepath.Join(world, "config"), home.EnvHome + "=" + rootDir})
		data, err := clitest.CombinedOutput(command)
		return string(data), err
	}
	if output, err := run("../not-a-log"); err == nil || output != "Invalid hook flusher log id\n" {
		t.Fatalf("invalid log dispatch = %q, %v", output, err)
	}
	logID := strings.ToUpper(talkUUID())
	if output, err := run(logID); err == nil || !strings.Contains(output, "\nRhook_flush=failed stage=storage\n") {
		t.Fatalf("missing queue dispatch = %q, %v", output, err)
	}
	if _, err := os.Lstat(rootDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worker provisioned an absent root: %v", err)
	}
}
