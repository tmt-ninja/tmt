package cli

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// promptUsageTestStore answers the one read promptUsageSample makes.
type promptUsageTestStore struct {
	ports.Store
	ports.RuntimeUsageStore
	target *core.RuntimeUsageTarget
	reads  int
	// pending answers HandoverPending; asked counts its calls.
	pending bool
	asked   int
}

func (s *promptUsageTestStore) HandoverPending(context.Context, core.IdentityID, uint64) (bool, error) {
	s.asked++
	return s.pending, nil
}

func (s *promptUsageTestStore) ReadRuntimeUsageTarget(context.Context, core.IdentityID) (*core.RuntimeUsageTarget, error) {
	s.reads++
	return s.target, nil
}

// A launched session's prompt takes a usage reading only under native's
// condition (provider_hook_command.rs :2836-2846): a payload, a launch
// owner, no consumption remembered yet and usage consent. Every other case,
// a spent bound included, gives no sample and leaves the prompt to commit.
func TestPromptUsageSampleFollowsNativesCondition(t *testing.T) {
	const session = "55555555-5555-4555-8555-555555555555"
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "owner"}
	binding := core.Binding{ID: "binding", IdentityID: "identity",
		Session: core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner, ProviderSessionID: new(session)}}
	source := "/world/projects/-workspace/" + session + ".jsonl"
	reading := &core.ConsumptionReading{Epoch: "33333333-3333-4333-8333-333333333333", Sequence: 1, ObservedAtMs: 7, Gap: true}
	remembered, err := json.Marshal(map[string]json.RawMessage{"consumption": usage.CounterDocument(
		&core.UsageCounterState{Value: *reading, Cursor: &core.UsageSourceCursor{Device: 1, Inode: 2, Offset: 3}})})
	if err != nil {
		t.Fatal(err)
	}
	if usage.Previous(usage.Document(&core.ResumeDriverState{Version: 4, JSON: string(remembered)})["consumption"]) == nil {
		t.Fatal("the fixture's remembered consumption is not one the collector would continue")
	}
	next := &core.ResumeDriverState{Version: 4, JSON: `{"consumption":{}}`}
	locator := "-workspace/" + session + ".jsonl"
	collected := func(context.Context, home.Root, core.RuntimeUsageTarget, *string, uint64) (*core.RuntimeUsageObservation, error) {
		return &core.RuntimeUsageObservation{NextState: next, Reading: reading, Locator: &locator, ObservedAtMs: 9}, nil
	}
	unowned := binding
	unowned.Session.LaunchOwner = nil
	for _, tc := range []struct {
		name    string
		binding core.Binding
		source  *string
		state   *core.ResumeDriverState
		session string
		collect promptUsageCollector
		spent   bool
		// pending is a handed-over request no turn has accompanied yet;
		// textless is a prompt hook whose payload carried no prompt text.
		pending  bool
		textless bool
		want     bool
		// reads is whether the store is asked at all.
		reads int
	}{
		{name: "all four terms hold", binding: binding, source: &source, collect: collected, want: true, reads: 1},
		{name: "a first activity state without a consumption", binding: binding, source: &source,
			state: &core.ResumeDriverState{Version: 3, JSON: `{"activity":{}}`}, collect: collected, want: true, reads: 1},
		{name: "no path in the payload", binding: binding, collect: collected, reads: 1},
		{name: "an empty path in the payload", binding: binding, source: new(""), collect: collected, reads: 1},
		{name: "no launch owner", binding: unowned, source: &source, collect: collected},
		{name: "a consumption is already remembered", binding: binding, source: &source,
			state: &core.ResumeDriverState{Version: 4, JSON: string(remembered)}, collect: collected, reads: 1},
		// Native's second term (:2839): woken_turn_start = a wake pending
		// and a prompt with text; it takes a reading although a
		// consumption is remembered.
		{name: "a woken turn starts with a consumption remembered", binding: binding, source: &source, pending: true,
			state: &core.ResumeDriverState{Version: 4, JSON: string(remembered)}, collect: collected, want: true, reads: 1},
		{name: "a wake pending but no prompt text", binding: binding, source: &source, pending: true, textless: true,
			state: &core.ResumeDriverState{Version: 4, JSON: string(remembered)}, collect: collected, reads: 1},
		{name: "a woken turn without a launch owner", binding: unowned, source: &source, pending: true,
			state: &core.ResumeDriverState{Version: 4, JSON: string(remembered)}, collect: collected},
		// This row's target holds no stored locator: no reading. The
		// stored locator has its own row below.
		{name: "a woken turn without a path in the payload", binding: binding, pending: true,
			state: &core.ResumeDriverState{Version: 4, JSON: string(remembered)}, collect: collected, reads: 1},
		{name: "no usage consent", binding: binding, source: &source, collect: claude.CollectQueuedUsage, reads: 1},
		{name: "a source the collector does not locate", binding: binding, source: &source, reads: 1,
			collect: func(context.Context, home.Root, core.RuntimeUsageTarget, *string, uint64) (*core.RuntimeUsageObservation, error) {
				return &core.RuntimeUsageObservation{Locator: &locator, ObservedAtMs: 9}, nil
			}},
		{name: "another session is remembered", binding: binding, source: &source, session: "other", collect: collected, reads: 1},
		{name: "the bound is spent", binding: binding, source: &source, collect: collected, spent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := t.TempDir()
			// The consent case reads Claude's settings: an empty private
			// config has no owned Stop entry.
			t.Setenv("HOME", world)
			t.Setenv("CLAUDE_CONFIG_DIR", world)
			remembered := session
			if tc.session != "" {
				remembered = tc.session
			}
			store := &promptUsageTestStore{target: &core.RuntimeUsageTarget{Binding: tc.binding, Driver: core.DriverClaude,
				Mode: "default", Session: remembered, State: tc.state, Fence: "fence"}, pending: tc.pending}
			called := false
			collect := func(ctx context.Context, root home.Root, target core.RuntimeUsageTarget, path *string, now uint64) (*core.RuntimeUsageObservation, error) {
				called = true
				if path == nil || *path != source {
					t.Errorf("the collector was given %v, want the payload's own path", path)
				}
				return tc.collect(ctx, root, target, path, now)
			}
			// Inside the commit reserve the read has no time left.
			limit := 10 * time.Second
			if tc.spent {
				limit = hookCommitReserve / 2
			}
			ctx, cancel := context.WithTimeout(t.Context(), limit)
			defer cancel()
			sample := promptUsageSample(ctx, home.Root{Dir: world}, store, tc.binding, core.DriverClaude, session, tc.source, !tc.textless, collect,
				func(context.Context, home.Root, core.RuntimeUsageTarget, uint64) (*core.RuntimeUsageObservation, error) {
					t.Error("the stored collector was called for a target with no stored locator")
					return nil, nil
				})
			if (sample != nil) != tc.want {
				t.Fatalf("sample = %+v, want one: %t", sample, tc.want)
			}
			// The pending handover is asked only where it can decide: a
			// prompt with text, and a consumption remembered or no path in
			// the payload (only a woken turn reads the stored locator).
			noPath := tc.source == nil || *tc.source == ""
			wantAsked := 0
			if tc.reads == 1 && (tc.state != nil && tc.state.Version == 4 || noPath) && !tc.textless && tc.session == "" {
				wantAsked = 1
			}
			if store.asked != wantAsked {
				t.Errorf("pending handover asked %d times, want %d", store.asked, wantAsked)
			}
			if store.reads != tc.reads {
				t.Errorf("store reads = %d, want %d", store.reads, tc.reads)
			}
			if wantCall := tc.reads == 1 && (tc.state == nil || tc.want) && tc.session == "" && !noPath; called != wantCall {
				t.Errorf("collector called = %t, want %t", called, wantCall)
			}
			if tc.want && (sample.NextState != next || sample.Reading != reading || sample.Locator != &locator || sample.ObservedAtMs != 9) {
				t.Errorf("sample = %+v, want the collector's state, reading, locator and time", sample)
			}
		})
	}
}

// promptTranscript reads only the payload's own member.
func TestPromptTranscriptReadsThePayloadsPath(t *testing.T) {
	for payload, want := range map[string]string{
		`{"hook_event_name":"UserPromptSubmit","transcript_path":"/a/b.jsonl"}`: "/a/b.jsonl",
		`{"hook_event_name":"UserPromptSubmit"}`:                                "",
		`{"transcript_path":7}`:                                                 "",
		`not json`:                                                              "",
	} {
		got := ""
		if path := promptTranscript([]byte(payload)); path != nil {
			got = *path
		}
		if got != want {
			t.Errorf("promptTranscript(%s) = %q, want %q", payload, got, want)
		}
	}
}

// A woken turn's prompt without a path is sampled from the stored locator
// (native provider_hook_command.rs :2847-2859: the payload's locator, or
// for woken_turn_start the stored one). Only a woken turn start does: a
// first sample without a path takes no reading, as native's sampling_turn
// with no locator (drivers/claude.rs :643-655).
func TestPromptUsageSampleReadsTheStoredLocatorForAWokenTurnWithoutAPath(t *testing.T) {
	const session = "55555555-5555-4555-8555-555555555555"
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "owner"}
	binding := core.Binding{ID: "binding", IdentityID: "identity",
		Session: core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner, ProviderSessionID: new(session)}}
	unowned := binding
	unowned.Session.LaunchOwner = nil
	locator := "-workspace/" + session + ".jsonl"
	reading := &core.ConsumptionReading{Epoch: "33333333-3333-4333-8333-333333333333", Sequence: 2, ObservedAtMs: 7}
	next := &core.ResumeDriverState{Version: 4, JSON: `{"consumption":{}}`}
	for name, tc := range map[string]struct {
		binding   core.Binding
		locator   *string
		pending   bool
		textless  bool
		noStored  bool
		reads     int
		asked     int
		collected int
	}{
		"woken, a stored locator":               {binding: binding, locator: &locator, pending: true, reads: 1, asked: 1, collected: 1},
		"woken, no stored locator":              {binding: binding, pending: true, reads: 1, asked: 1},
		"not woken, a stored locator":           {binding: binding, locator: &locator, reads: 1, asked: 1},
		"a wake pending but no prompt text":     {binding: binding, locator: &locator, pending: true, textless: true},
		"woken, no launch owner":                {binding: unowned, locator: &locator, pending: true},
		"woken, a driver with no stored reader": {binding: binding, locator: &locator, pending: true, noStored: true},
	} {
		t.Run(name, func(t *testing.T) {
			store := &promptUsageTestStore{target: &core.RuntimeUsageTarget{Binding: tc.binding, Driver: core.DriverClaude,
				Mode: "default", Session: session, Fence: "fence", Locator: tc.locator}, pending: tc.pending}
			collected := 0
			var stored storedUsageCollector = func(_ context.Context, root home.Root, target core.RuntimeUsageTarget, _ uint64) (*core.RuntimeUsageObservation, error) {
				collected++
				if root.Dir != "/root" || target.Locator != tc.locator {
					t.Errorf("the stored collector was given %q and %+v", root.Dir, target)
				}
				return &core.RuntimeUsageObservation{NextState: next, Reading: reading, Locator: &locator, ObservedAtMs: 9}, nil
			}
			if tc.noStored {
				stored = nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			sample := promptUsageSample(ctx, home.Root{Dir: "/root"}, store, tc.binding, core.DriverClaude, session, nil, !tc.textless,
				func(context.Context, home.Root, core.RuntimeUsageTarget, *string, uint64) (*core.RuntimeUsageObservation, error) {
					t.Error("the payload's collector was called without a path")
					return nil, nil
				}, stored)
			if (sample != nil) != (tc.collected == 1) || store.reads != tc.reads || store.asked != tc.asked || collected != tc.collected {
				t.Fatalf("sample %+v, store reads %d, pending asked %d, stored collector called %d; want a sample: %t, %d, %d, %d",
					sample, store.reads, store.asked, collected, tc.collected == 1, tc.reads, tc.asked, tc.collected)
			}
			if sample != nil && (sample.NextState != next || sample.Reading != reading || sample.Locator != &locator || sample.ObservedAtMs != 9) {
				t.Errorf("sample = %+v, want the stored collector's state, reading, locator and time", sample)
			}
		})
	}
}

// Native falls to the stored locator whenever the payload gives none, which
// includes a path the driver does not accept as a locator
// (provider_hook_command.rs :2847-2859: consumption_locator(payload).or_else
// for woken_turn_start). A path the collector refuses and a woken turn: the
// stored locator is read; not woken: nothing, as with no path.
func TestPromptUsageSampleReadsTheStoredLocatorWhenThePayloadsPathIsRefused(t *testing.T) {
	const session = "55555555-5555-4555-8555-555555555555"
	owner := core.ProcessIncarnation{PID: 41, StartIdentity: "owner"}
	binding := core.Binding{ID: "binding", IdentityID: "identity",
		Session: core.BindingSessionState{RuntimeState: "running", LaunchOwner: &owner, ProviderSessionID: new(session)}}
	outside := "/elsewhere/" + session + ".jsonl"
	locator := "-workspace/" + session + ".jsonl"
	reading := &core.ConsumptionReading{Epoch: "33333333-3333-4333-8333-333333333333", Sequence: 2, ObservedAtMs: 7}
	next := &core.ResumeDriverState{Version: 4, JSON: `{"consumption":{}}`}
	remembered, err := json.Marshal(map[string]json.RawMessage{"consumption": usage.CounterDocument(
		&core.UsageCounterState{Value: *reading, Cursor: &core.UsageSourceCursor{Device: 1, Inode: 2, Offset: 3}})})
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		state    *core.ResumeDriverState
		locator  *string
		pending  bool
		textless bool
		noStored bool
		asked    int
		stored   int
	}{
		"woken, nothing remembered":             {locator: &locator, pending: true, asked: 1, stored: 1},
		"woken, a consumption remembered":       {state: &core.ResumeDriverState{Version: 4, JSON: string(remembered)}, locator: &locator, pending: true, asked: 1, stored: 1},
		"not woken, nothing remembered":         {locator: &locator, asked: 1},
		"woken, no stored locator":              {pending: true},
		"a wake pending but no prompt text":     {locator: &locator, pending: true, textless: true},
		"woken, a driver with no stored reader": {locator: &locator, pending: true, noStored: true},
	} {
		t.Run(name, func(t *testing.T) {
			store := &promptUsageTestStore{target: &core.RuntimeUsageTarget{Binding: binding, Driver: core.DriverClaude,
				Mode: "default", Session: session, Fence: "fence", State: tc.state, Locator: tc.locator}, pending: tc.pending}
			called := 0
			var stored storedUsageCollector = func(context.Context, home.Root, core.RuntimeUsageTarget, uint64) (*core.RuntimeUsageObservation, error) {
				called++
				return &core.RuntimeUsageObservation{NextState: next, Reading: reading, Locator: &locator, ObservedAtMs: 9}, nil
			}
			if tc.noStored {
				stored = nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			sample := promptUsageSample(ctx, home.Root{Dir: "/root"}, store, binding, core.DriverClaude, session, &outside, !tc.textless,
				// The driver's answer for a path outside its root: an admitted
				// gap with no locator.
				func(context.Context, home.Root, core.RuntimeUsageTarget, *string, uint64) (*core.RuntimeUsageObservation, error) {
					return &core.RuntimeUsageObservation{ObservedAtMs: 8}, nil
				}, stored)
			if (sample != nil) != (tc.stored == 1) || called != tc.stored || store.asked != tc.asked {
				t.Fatalf("sample %+v, stored collector called %d, pending asked %d; want a sample: %t, %d, %d",
					sample, called, store.asked, tc.stored == 1, tc.stored, tc.asked)
			}
			if sample != nil && (sample.Reading != reading || sample.Locator != &locator) {
				t.Errorf("sample = %+v, want the stored collector's reading and locator", sample)
			}
		})
	}
}
