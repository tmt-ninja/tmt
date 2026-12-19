package storage_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/digest"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Time the real claim, fit, render and settlement on equivalent stores.
// Keep fixture setup and provider transport outside the measurement.
func TestDisciplineDeliveryCost(t *testing.T) {
	const samples = 40
	ctx := t.Context()
	var base time.Duration
	for _, enabled := range []bool{false, true} {
		s, seat, seed := storage.DisciplineFixture(t, enabled)
		var times []time.Duration
		for i := range samples {
			seed(uint64(i + 1))
			now := uint64(11000 + 2*i)
			start := time.Now()
			claim, err := digest.ClaimChecklist(ctx, s, digest.ClaimInput{IdentityID: seat, Opportunity: core.DigestOpportunityIdle, NowMs: now})
			if err != nil || claim == nil {
				t.Fatal(i, err)
			}
			if err := digest.SettleClaim(ctx, s, claim.Batch, ports.DeliveryDelivered, false, now+1); err != nil {
				t.Fatal(err)
			}
			times = append(times, time.Since(start))
			if len(claim.Page.Items) != 1 || strings.HasSuffix(claim.Text, "\nReminder: Check the issue.") != enabled {
				t.Fatalf("delivery %d enabled=%t: %q", i, enabled, claim.Text)
			}
		}
		page, err := s.ReadHistory(ctx, core.DigestChecklistQuery{IdentityID: seat, NowMs: 13000, Limit: samples})
		if err != nil || len(page.Checklists) != samples {
			t.Fatal(len(page.Checklists), err)
		}
		for _, h := range page.Checklists {
			if h.Outcome != core.DigestStateDelivered || (h.Discipline != nil) != enabled || enabled && h.Discipline.Result != "attached" {
				t.Fatal(h)
			}
		}
		slices.Sort(times)
		p95 := times[samples*95/100-1]
		if !enabled {
			base = p95
		}
		t.Logf("passive=%t n=%d p50=%s p95=%s added=%s", enabled, samples, times[samples/2-1], p95, p95-base)
	}
}
