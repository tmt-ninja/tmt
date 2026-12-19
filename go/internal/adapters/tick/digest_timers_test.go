package tick

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestTimerPass(t *testing.T) {
	ctx := t.Context()
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "data"))
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const owner = "22222222-2222-4222-8222-222222222222"
	const team = "11111111-1111-4111-8111-111111111111"
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: owner, Name: "Owner", CanonicalName: "owner", Lifetime: core.LifetimeSaved}, 1000); err != nil {
			return err
		}
		yes := "true"
		if _, err := tx.Identities().ApplyMetadata(owner, []core.MetadataChange{{Key: "user", Value: &yes}}); err != nil {
			return err
		}
		_, err := tx.Rooms().Put(team, core.RoomWrite{Name: "core", MemberIDs: []core.IdentityID{owner}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	const now = 3600000
	for _, id := range []string{"observe", "script", "send", "active"} {
		rev := uint64(0)
		rule := core.DigestRule{Mode: "enforce", Trigger: core.DigestRuleTrigger{Kind: "timer", Cron: "0 * * * *"}, Output: core.DigestRuleOutput{Prompt: id}}
		if id == "active" {
			rule.Trigger.Kind = "discipline"
			rule.Trigger.Mode = "active"
		}
		if id == "observe" {
			rule.Mode = "observe"
		}
		if id == "script" {
			rule.Check = core.DigestRuleCheck{Kind: "script", Body: "never"}
		}
		if _, err := store.DigestRules(ctx, "set", core.DigestRuleInput{Team: "core", Id: id, IfRevision: &rev, Reason: "test", Rule: &rule}, owner, now); err != nil {
			t.Fatal(err)
		}
	}
	var sends []string
	send := func(ctx context.Context, s *storage.Storage, timer storage.DigestTimer) (core.DispatchAcceptance, error) {
		sends = append(sends, timer.ID)
		item, err := storage.NewRequestService(s, fixedClockMs(now)).SendDigestTimer(ctx, timer, 30)
		return item.Acceptance, err
	}
	pass := func(ms uint64) {
		t.Helper()
		if err := runTimers(ctx, root, store, ms, nil, func() bool { return true }, func() error { return nil }, send); err != nil {
			t.Fatal(err)
		}
	}
	pass(now)
	pass(now)
	if !slices.Equal(sends, []string{"active", "send"}) {
		t.Fatalf("dispatch attempts %v", sends)
	}
	var samples []time.Duration
	for range 200 {
		start := time.Now()
		pass(now + 60000)
		samples = append(samples, time.Since(start))
	}
	if len(sends) != 2 {
		t.Fatal("idle tick sent")
	}
	slices.Sort(samples)
	t.Logf("idle timer pass n=200 p50=%s p95=%s", samples[99], samples[189])
}
