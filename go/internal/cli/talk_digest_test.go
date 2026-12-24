package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

type heldTalkRequests struct {
	ports.RequestService
	accept func(core.PrepareRequest, bool) (core.PreparedRequest, error)
}

// The held recipient's driver does not capture replies (#7126).
func (heldTalkRequests) ReplyCapturingDriver(context.Context, core.IdentityID) (core.DriverName, error) {
	return "", nil
}

func (f heldTalkRequests) Prepare(_ context.Context, in core.PrepareRequest) (core.PreparedRequest, error) {
	return f.accept(in, false)
}

func (f heldTalkRequests) Enqueue(_ context.Context, in core.PrepareRequest) (core.PreparedRequest, error) {
	return f.accept(in, true)
}

func TestTalkUnknownTargetReturnsBeforeCallerDiscovery(t *testing.T) {
	store, _, _ := requestIdentitiesFixture()
	world := t.TempDir()
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	t.Chdir(world)
	app := application{
		store: store,
		caller: callerSelector{
			lookup: func(string) (string, bool) {
				t.Fatal("unknown target consulted the caller")
				return "", false
			},
			probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
				t.Fatal("unknown target probed a pane")
				return core.EndpointProbe{}, nil
			},
		},
		requests: heldTalkRequests{accept: func(core.PrepareRequest, bool) (core.PreparedRequest, error) {
			t.Fatal("unknown target prepared an exchange")
			return core.PreparedRequest{}, nil
		}},
	}
	for _, target := range []string{"NeverCreated", "invalid\nname"} {
		inv, invalid := parse([]string{"talk", target, "message", "--json"})
		if invalid != nil {
			t.Fatal(invalid)
		}
		report := app.runRequest(t.Context(), resolvedRoot(root), inv, nil)
		failure, ok := report.(*output.Failure)
		if !ok || failure.Code != "NAME_NOT_FOUND" || failure.Status != 3 {
			t.Fatalf("unknown target %q: %+v", target, report)
		}
	}
}

func TestTalkDigestHoldReturnsWithoutAWaiterOrHostIO(t *testing.T) {
	for _, tc := range []struct {
		name   string
		bound  bool
		detach bool
	}{
		{name: "bound", bound: true},
		{name: "bound_detached", bound: true, detach: true},
		{name: "unbound"},
		{name: "unbound_detached", detach: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, recipient, _ := requestIdentitiesFixture()
			const requestID = "req_11111111-0000-4000-8000-000000000000"
			bindings := callerBindingRepo{}
			if tc.bound {
				bindings.row = core.Binding{IdentityID: recipient.ID, PaneID: "%7", Server: core.ServerEvidence{Host: "tmux"}}
			}
			app := application{
				store: callerTestStore{tx: callerTestTx{identityTxFake: identityTxFake{records: store.records}, bindings: bindings}},
				requests: heldTalkRequests{accept: func(in core.PrepareRequest, enqueue bool) (core.PreparedRequest, error) {
					wantPolicy := core.RequestDeliveryPolicy{
						Kind: core.DigestKindReview, Mode: core.RequestDeliveryRequest, Automatic: true, Urgent: true,
					}
					if !enqueue || in.Wait == tc.detach || in.DeliveryPolicy == nil || *in.DeliveryPolicy != wantPolicy {
						t.Fatalf("prepare: %+v, enqueue %t", in, enqueue)
					}
					var until uint64 // A zero deadline is still a held acceptance.
					return core.PreparedRequest{RequestID: requestID, DigestUntilMs: &until}, nil
				}},
			}
			report := app.talk(t.Context(), talkPlan{
				target: "worker", message: "review", timeout: time.Second, detach: tc.detach,
				digestKind: core.DigestKindReview, urgent: true,
			})
			var stdout, stderr bytes.Buffer
			if status := publish(&stdout, &stderr, report, true); status != 0 || stderr.Len() != 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
			}
			var doc map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
				t.Fatal(err)
			}
			if doc["status"] != "queued" || doc["digest"] != true ||
				doc["digestUntilMs"] != float64(0) || doc["remainingMs"] != float64(0) ||
				doc["notification"] != "held" || doc["waitingFor"] != "digest_checklist" ||
				doc["pane"] != nil || doc["offline"] != nil || doc["recipientIdentityId"] != string(recipient.ID) {
				t.Fatalf("held report: %v", doc)
			}
			stdout.Reset()
			if err := report.Human(&stdout); err != nil {
				t.Fatal(err)
			}
			want := "Queued " + requestID + ": worker is in digest mode for 0 seconds (until UTC epoch 0 ms); delivery is in its next checklist.\n" +
				"hint: retrieve it later with " + flavor.Binary + " result " + requestID + "\n"
			if stdout.String() != want {
				t.Fatalf("held human output: %q", &stdout)
			}
		})
	}
}

func TestUnboundTalkPersistsDigestHoldAndUrgentBypass(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", world)
	root := storagetest.Seed(t, filepath.Join(world, "go"))
	t.Setenv(home.EnvHome, root.Dir)
	t.Chdir(world)
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	_, member, owner := requestIdentitiesFixture()
	now := uint64(wallClock{}.NowMs())
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(*member, now); err != nil {
			return err
		}
		return tx.Identities().Insert(*owner, now)
	}); err != nil {
		t.Fatal(err)
	}
	policy := core.DigestPolicyWrite{IdentityID: member.ID, OwnerID: owner.ID, SetterID: owner.ID, NowMs: now, UntilMs: now + 60_000}
	if _, err := store.WritePolicy(t.Context(), policy); err != nil {
		t.Fatal(err)
	}

	app := application{store: store, requests: storage.NewRequestService(store, wallClock{})}
	talk := func(args ...string) talkReport {
		t.Helper()
		args = append([]string{"talk", "Worker", "message"}, args...)
		inv, problem := parse(args)
		if problem != nil {
			t.Fatal(problem)
		}
		plan, problem := prepareTalk(root, inv)
		if problem != nil {
			t.Fatal(problem)
		}
		report, ok := app.talk(t.Context(), plan).(talkReport)
		if !ok {
			t.Fatal("expected a queued report from real storage")
		}
		return report
	}
	held := talk("--kind", "decision")
	if !held.Digest || held.DigestUntilMs == nil || *held.DigestUntilMs != policy.UntilMs {
		t.Fatalf("held request: %+v", held)
	}
	urgent := talk("--urgent", "--detach")
	if urgent.Digest || !urgent.Offline || urgent.Status != "queued" {
		t.Fatalf("urgent bypass: %+v", urgent)
	}
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		for _, report := range []talkReport{held, urgent} {
			attempt, err := tx.Requests().FindByID(report.RequestID)
			if err != nil || attempt == nil || attempt.WaitActive || attempt.Status != core.AttemptQueued {
				t.Fatalf("durable request %s: %+v, %v", report.RequestID, attempt, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	view, err := store.ReadPolicies(t.Context(), core.DigestIdentityQuery{IdentityIDs: []core.IdentityID{member.ID}, NowMs: now})
	if err != nil || len(view) != 1 || view[0].HeldCount != 1 {
		t.Fatalf("durable Digest hold: %+v, %v", view, err)
	}
	normal := talk("--priority", "normal")
	if normal.Priority != "normal" || normal.DigestUntilMs == nil || *normal.DigestUntilMs != policy.UntilMs {
		t.Fatalf("normal: %+v", normal)
	}
	checkLow := func(want uint64, kind core.RequestKind, args ...string) {
		t.Helper()
		low := talk(append([]string{"--priority", "low"}, args...)...)
		if !low.Digest || low.Priority != "low" || low.DigestUntilMs == nil || low.LowMaxWaitMs != want {
			t.Fatalf("low: %+v", low)
		}
		if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			attempt, err := tx.Requests().FindByID(low.RequestID)
			if err != nil || attempt == nil || attempt.Kind != kind || attempt.WaitActive || *low.DigestUntilMs != attempt.PreparedAtMs+want {
				t.Fatalf("stored %s: %+v, %v", low.RequestID, attempt, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		wire, err := low.MarshalJSON()
		var got struct{ LowMaxWaitMs uint64 }
		if err != nil || json.Unmarshal(wire, &got) != nil || got.LowMaxWaitMs != want {
			t.Fatalf("low JSON: %s, %v", wire, err)
		}
		var human bytes.Buffer
		if err := low.Human(&human); err != nil || bytes.Contains(human.Bytes(), []byte("No reply requested")) != (kind == core.RequestKindAnnouncement) {
			t.Fatalf("human output: %q, %v", human.String(), err)
		}
	}
	checkLow(3_600_000, core.RequestKindRequest, "--timeout", "10")
	if err := os.WriteFile(filepath.Join(root.Dir, "digest.toml"), []byte("lowInterval='2m'\n[members."+string(member.ID)+"]\nmode='auto'\nlowInterval='90s'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	checkLow(90_000, core.RequestKindRequest, "--kind", "review", "--detach")
	checkLow(30_000, core.RequestKindRequest, "--max-wait", "30s")
	checkLow(3_600_000, core.RequestKindAnnouncement, "--no-reply", "--max-wait", "60m")

	// An explicit fyi says all three facts, in both outputs.
	note := talk("--kind", "fyi")
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		attempt, err := tx.Requests().FindByID(note.RequestID)
		if err != nil || attempt == nil || attempt.Kind != core.RequestKindAnnouncement || attempt.WaitActive {
			t.Fatalf("stored fyi: %+v, %v", attempt, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wire, err := note.MarshalJSON()
	var fyi map[string]any
	if err != nil || json.Unmarshal(wire, &fyi) != nil || fyi["priority"] != "low" || fyi["replyExpected"] != false ||
		fyi["lowMaxWaitMs"] != float64(90_000) || fyi["digestUntilMs"] != float64(*note.DigestUntilMs) {
		t.Fatalf("fyi JSON: %s, %v", wire, err)
	}
	var human bytes.Buffer
	if err := note.Human(&human); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Queued low-priority message " + string(note.RequestID), "at the latest in 90 seconds", "No reply requested."} {
		if !strings.Contains(human.String(), want) {
			t.Fatalf("fyi output lost %q: %s", want, &human)
		}
	}
	if strings.Contains(human.String(), "tmt result") {
		t.Fatalf("fyi output offers a result: %s", &human)
	}
	// A named priority keeps the ordinary hold, still without a reply.
	human.Reset()
	if ordinary := talk("--kind", "fyi", "--priority", "normal"); ordinary.Priority != "normal" || ordinary.LowMaxWaitMs != 0 ||
		ordinary.Human(&human) != nil || !strings.Contains(human.String(), "is in digest mode for") || !strings.Contains(human.String(), "No reply requested.") {
		t.Fatalf("normal fyi: %+v %s", ordinary, &human)
	}
	// Without a Digest policy an unbound recipient keeps it in the inbox.
	inv, problem := parse([]string{"talk", "Lead", "message", "--kind", "fyi"})
	if problem != nil {
		t.Fatal(problem)
	}
	plan, problem := prepareTalk(root, inv)
	if problem != nil {
		t.Fatal(problem)
	}
	human.Reset()
	if kept, ok := app.talk(t.Context(), plan).(talkReport); !ok || kept.Priority != "low" || kept.DigestUntilMs != nil || !kept.Offline ||
		kept.Human(&human) != nil || !strings.Contains(human.String(), "inbox pull.\nNo reply requested.\n") {
		t.Fatalf("fyi without a Digest: %+v %s", kept, &human)
	}
	// --reply keeps the receipt at low priority.
	human.Reset()
	if asked := talk("--kind", "fyi", "--reply"); asked.Priority != "low" || asked.noReply ||
		asked.Human(&human) != nil || !strings.Contains(human.String(), "result "+string(asked.RequestID)) {
		t.Fatalf("fyi with a reply: %+v %s", asked, &human)
	}
	for range 2 {
		grant := talk("--priority", "urgent", "--detach")
		if grant.Priority != "urgent" || grant.Digest {
			t.Fatalf("grant: %+v", grant)
		}
	}
	limited := talk("--priority", "urgent", "--detach", "--json")
	var stdout, stderr bytes.Buffer
	if status := publish(&stdout, &stderr, limited, true); status != 0 || !limited.Digest || !bytes.Contains(stdout.Bytes(), []byte(`"reason":"urgent_limit"`)) || !bytes.Contains(stdout.Bytes(), []byte(`"priority":"normal"`)) {
		t.Fatalf("downgrade: %s %s", stdout.String(), stderr.String())
	}
}

func TestTalkLowMaxWaitAndHelp(t *testing.T) {
	var help bytes.Buffer
	if err := renderHelp(&help, []string{"talk"}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"--priority", "--max-wait", "next turn", "60m", "--no-reply"} {
		if !bytes.Contains(help.Bytes(), []byte(text)) {
			t.Errorf("missing %q in talk help", text)
		}
	}
	for _, priority := range []string{"", "normal", "urgent"} {
		args := []string{"talk", "worker", "message", "--max-wait", "1m"}
		if priority != "" {
			args = append(args, "--priority", priority)
		}
		if _, failure := parse(args); failure == nil {
			t.Errorf("accepted %v", args)
		}
	}
	for _, wait := range []string{"29999ms", "3600001ms", "0", "30.0001s", "later"} {
		inv, failure := parse([]string{"talk", "worker", "message", "--priority", "low", "--max-wait", wait})
		if failure != nil {
			t.Fatal(failure)
		}
		if _, failure := prepareTalk(home.Root{Dir: t.TempDir()}, inv); failure == nil || failure.Code != "USAGE_ERROR" {
			t.Errorf("invalid max wait %q: %v", wait, failure)
		}
	}
}

func TestTalkPriorityGrammar(t *testing.T) {
	for _, p := range []string{"urgent", "normal", "low"} {
		inv, fail := parse([]string{"talk", "worker", "hello", "--priority", p, "--kind", "review", "--json"})
		if fail != nil || inv.options["priority"] != p || inv.options["kind"] != "review" {
			t.Fatalf("%s: %v", p, fail)
		}
	}
	for _, args := range [][]string{{"talk", "worker", "hello", "--priority", "high"}, {"talk", "worker", "hello", "--urgent", "--priority", "low"}, {"talk", "worker", "hello", "--no-reply", "--priority", "low", "--timeout", "10"}} {
		if _, fail := parse(args); fail == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

// Only a kind the sender typed changes the defaults, and a named flag wins.
func TestTalkExplicitFyiDefaults(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	t.Chdir(world)
	for _, tc := range []struct {
		args     []string
		priority string
		noReply  bool
	}{
		{nil, "", false},
		{[]string{"--detach"}, "", false},
		{[]string{"--kind", "decision"}, "", false},
		{[]string{"--kind", "review"}, "", false},
		{[]string{"--kind", "fyi"}, "low", true},
		{[]string{"--kind=fyi", "--detach"}, "low", true},
		{[]string{"--kind", "fyi", "--max-wait", "1m"}, "low", true},
		{[]string{"--kind", "fyi", "--priority", "normal"}, "normal", true},
		{[]string{"--kind", "fyi", "--priority", "urgent"}, "urgent", true},
		{[]string{"--kind", "fyi", "--urgent"}, "urgent", true},
		{[]string{"--kind", "fyi", "--reply"}, "low", false},
		{[]string{"--kind", "fyi", "--timeout", "10"}, "low", false},
		{[]string{"--kind", "fyi", "--priority", "normal", "--reply"}, "normal", false},
		{[]string{"--kind", "fyi", "--no-reply", "--urgent"}, "urgent", true},
		{[]string{"--kind", "fyi", "--passthrough"}, "", false},
		{[]string{"--reply"}, "", false},
	} {
		inv, failure := parse(append([]string{"talk", "worker", "message"}, tc.args...))
		if failure != nil {
			t.Fatalf("%v: %+v", tc.args, failure)
		}
		plan, failure := prepareTalk(root, inv)
		if failure != nil {
			t.Fatalf("%v: %+v", tc.args, failure)
		}
		if plan.priority != tc.priority || plan.noReply != tc.noReply {
			t.Errorf("%v: priority %q, no reply %t", tc.args, plan.priority, plan.noReply)
		}
	}
	for _, args := range [][]string{
		{"--reply", "--no-reply"},
		{"--kind", "fyi", "--reply", "--no-reply"},
		{"--reply", "--passthrough"},
		{"--kind", "fyi", "--priority", "normal", "--max-wait", "1m"},
		{"--kind", "fyi", "--no-reply", "--timeout", "10"},
	} {
		if _, failure := parse(append([]string{"talk", "worker", "message"}, args...)); failure == nil || failure.Code != "USAGE_ERROR" {
			t.Errorf("accepted %v: %+v", args, failure)
		}
	}
}

func TestTheTextOfAScrolledPaneSaysNotToSendAgain(t *testing.T) {
	var out strings.Builder
	report := talkReport{RequestID: "req_1", Target: "worker", Status: "queued", WaitingFor: "pane_in_mode"}
	if err := report.Human(&out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"nothing was typed", "goes out by itself", "do not send it again"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("%q is missing: %s", want, out.String())
		}
	}
}
