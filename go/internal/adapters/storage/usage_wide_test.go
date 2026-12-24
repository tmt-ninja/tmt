package storage

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// A wide bucket answers from rollup rows. It must equal the sum of the fine
// rows, for every kind of sample that the writer records.
func TestWideUsageBucketsEqualTheirFineRows(t *testing.T) {
	const start = uint64(9_000_000)
	for _, names := range []int{1, 3, 6} {
		for seed := range uint64(4) {
			t.Run(fmt.Sprintf("%d names, seed %d", names, seed), func(t *testing.T) {
				store := runtimeUsageFixture(t)
				random := rand.New(rand.NewPCG(seed, uint64(names)))
				editResumeFixture(t, store, `INSERT INTO consumption_sources(identity_id,binding_id,driver,session) VALUES (?,?,'claude','s')`, bindingOwnerID, bindingID1)
				total, sequence, name, epoch := core.UsageTokens{}, uint64(0), 0, 1
				now := start
				err := store.transact(t.Context(), false, func(r records) error {
					for now < start+2*3_600_000 {
						now += 1000 + random.Uint64N(9000)
						if random.IntN(200) == 0 {
							now += random.Uint64N(900_000)
						}
						if random.IntN(100) == 0 {
							if err := recordUsageSample(r, bindingOwnerID, nil, now); err != nil {
								return err
							}
							continue
						}
						if random.IntN(60) == 0 {
							name, epoch = random.IntN(names), epoch+1
							total, sequence = core.UsageTokens{}, 0
						}
						sequence++
						next := &core.ConsumptionLatest{Driver: core.DriverName(fmt.Sprintf("driver%d", name)), Session: fmt.Sprint("s", epoch)}
						reading := &next.Consumption
						if random.IntN(3) > 0 {
							grown := core.UsageTokens{InputTokens: 10 + random.Uint64N(90), OutputTokens: random.Uint64N(9), CachedInputTokens: random.Uint64N(10)}
							total = addUsageTokens(total, grown)
							if random.IntN(40) > 0 {
								write := random.Uint64N(9)
								reading.DeltaByModel = []core.UsageModel{{ModelID: fmt.Sprint("model-", random.IntN(names)), UsageTokens: grown, CacheWriteTokens: &write}}
							}
						}
						reading.UsageTokens, reading.Sequence, reading.ObservedAtMs = total, sequence, now
						reading.Epoch = fmt.Sprintf("11111111-1111-4111-8111-%012d", epoch)
						reading.Complete = random.IntN(50) > 0
						if err := recordUsageSample(r, bindingOwnerID, next, now); err != nil {
							return err
						}
					}
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				through := now / usageFineWidth * usageFineWidth
				var fine []storedUsageBucket
				err = store.transact(t.Context(), true, func(r records) error {
					var err error
					fine, err = readUsageBuckets(r, bindingOwnerID, through-usageFineRetention, through, false)
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				for _, window := range []uint64{55_000, 1_795_000, 3_595_000, 3_600_000} {
					for _, buckets := range []uint64{1, 2, 5, 6, 120} {
						want, err := projectUsageWindow(fine, window, through, usageFineWidth, buckets)
						if err != nil {
							t.Fatal(err)
						}
						page, err := store.ConsumptionHistory(t.Context(), core.ConsumptionHistoryQuery{IdentityIDs: []core.IdentityID{bindingOwnerID},
							WindowsMs: []uint64{window}, MaxBuckets: buckets, NowMs: now, ThroughMs: &through})
						if err != nil {
							t.Fatal(err)
						}
						if got := page.Identities[0].Windows[0]; !reflect.DeepEqual(got, want) {
							t.Fatalf("window %d in %d buckets\n got %+v\nwant %+v", window, buckets, got, want)
						}
					}
				}
			})
		}
	}
}

// One total of an hour reads the edges and the rollup rows, not each sample.
func TestAWideUsageWindowReadsFewRows(t *testing.T) {
	store := runtimeUsageFixture(t)
	const through = uint64(10_805_000)
	insert := func(table string, width, tokens uint64) {
		var values []string
		for from := through - 7_205_000; from < through; from += width {
			from = from / width * width
			values = append(values, fmt.Sprintf(`('%s',%d,%d,0,0,%d,1,0,0,'{"byModel":[{"modelId":"m","inputTokens":%d,"outputTokens":0,"cachedInputTokens":0}],"byDriver":[{"driver":"claude","inputTokens":%d,"outputTokens":0,"cachedInputTokens":0}]}')`,
				bindingOwnerID, from, tokens, width, tokens, tokens))
		}
		editResumeFixture(t, store, "INSERT INTO "+table+"(identity_id,from_ms,input_tokens,output_tokens,cached_input_tokens,covered_ms,complete,gap,discontinuous,details) VALUES "+strings.Join(values, ","))
	}
	insert("consumption_buckets", usageFineWidth, 1)
	insert("consumption_tier5m", usageRollupWidth, 60)
	err := store.transact(t.Context(), true, func(r records) error {
		rows, err := readWideUsageBuckets(r, bindingOwnerID, through-3_595_000, through, 3_595_000)
		if err != nil {
			return err
		}
		var tokens uint64
		for _, row := range rows {
			tokens += row.InputTokens
		}
		if len(rows) > 2*60+12 || tokens != 719 || !slices.IsSortedFunc(rows, func(a, b storedUsageBucket) int { return int(a.FromMs) - int(b.FromMs) }) {
			t.Errorf("%d rows, %d tokens", len(rows), tokens)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
