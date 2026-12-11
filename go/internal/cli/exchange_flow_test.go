package cli

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestExchangeFlowNativeDurationAndSelectorRules(t *testing.T) {
	for _, tc := range []struct {
		options []string
		window  uint64
		bucket  uint64
	}{
		{nil, core.ExchangeFlowDefaultWindowMs, core.ExchangeFlowBucketMs},
		{[]string{"--since", "30d"}, core.ExchangeFlowMaxWindowMs, core.ExchangeFlowBucketMs},
		{[]string{"--since", "7d", "--bucket", "7d"}, 604_800_000, 604_800_000},
		{[]string{"--since", "1ms", "--bucket", "1800"}, 1, core.ExchangeFlowBucketMs},
	} {
		inv, failure := parse(append([]string{"x", "flow", "--json"}, tc.options...))
		if failure != nil || inv.flow.windowMs != tc.window || inv.flow.bucketMs != tc.bucket {
			t.Errorf("%v: got %+v, %v", tc.options, inv.flow, failure)
		}
	}
	for _, args := range [][]string{
		{"x", "flow", "--bucket", "0"},
		{"x", "flow", "--bucket", "45m"},
		{"x", "flow", "--bucket", "31d"},
		{"x", "flow", "--bucket", "1.5h"},
		{"x", "flow", "--since", "0"},
		{"x", "flow", "--since", "31d"},
		{"x", "flow", "--since", "18446744073709551615s"},
		{"x", "flow", "--identity", "Reader"},
		{"x", "--identity", "Reader", "flow"},
		{"x", "flow", "--limit", "1"},
	} {
		if _, failure := parse(args); failure == nil || failure.Code != "USAGE_ERROR" {
			t.Errorf("%v: got %v, want USAGE_ERROR", args, failure)
		}
	}
}

type exchangeFlowFixture struct {
	ports.RequestService
	read func(uint64) core.ExchangeFlowReport
}

func (f exchangeFlowFixture) ReadExchangeFlow(_ context.Context, window uint64) (core.ExchangeFlowReport, error) {
	return f.read(window), nil
}

func TestExchangeFlowJSONDoesNotReadCallerOrIdentityNames(t *testing.T) {
	world := t.TempDir()
	t.Setenv("HOME", filepath.Join(world, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(world, "config"))
	t.Setenv("TMT_HOME", filepath.Join(world, "native"))
	t.Setenv(flavor.EnvHome, filepath.Join(world, "state"))
	const since = 1_791_633_600_000
	receiver := core.IdentityID("aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa")
	app := application{
		caller: callerSelector{lookup: func(string) (string, bool) { t.Fatal("flow consulted the caller"); return "", false }},
		// An identity-name read would fail: only the aggregate reader exists.
		requests: exchangeFlowFixture{read: func(window uint64) core.ExchangeFlowReport {
			if window != core.ExchangeFlowDefaultWindowMs {
				t.Fatalf("window = %d", window)
			}
			return core.ExchangeFlowReport{ObservedAtMs: since + core.ExchangeFlowDefaultWindowMs, SinceMs: since, Rows: []core.ExchangeFlowRow{
				{RecipientIdentityID: &receiver, Kind: core.ExchangeFlowTalk, BucketStartMs: since, Count: 1, Bytes: 5},
				{RecipientIdentityID: &receiver, Kind: core.ExchangeFlowTalk, BucketStartMs: since + core.ExchangeFlowBucketMs, Count: 2, Bytes: 7},
			}}
		}},
	}
	var stdout, stderr bytes.Buffer
	status := app.run(t.Context(), []string{"x", "flow", "--bucket", "24h", "--json"}, &stdout, &stderr)
	want := "{\"observedAtMs\":1791720000000,\"sinceMs\":1791633600000,\"bucketMs\":86400000," +
		"\"rows\":[{\"senderIdentityId\":null,\"recipientIdentityId\":\"aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa\"," +
		"\"kind\":\"talk\",\"bucketStartMs\":1791633600000,\"count\":3,\"bytes\":12}]}\n"
	if status != 0 || stderr.Len() != 0 || stdout.String() != want {
		t.Fatalf("exit %d, stdout %q, stderr %q", status, &stdout, &stderr)
	}
}

func TestExchangeFlowHumanUsesCurrentNamesAndUTCBucketTotals(t *testing.T) {
	const since = 1_791_633_600_000
	active := core.IdentityID("aaaaaaaa-aaaa-4aaa-aaaa-aaaaaaaaaaaa")
	retired := core.IdentityID("11111111-1111-4111-8111-111111111111")
	report := exchangeFlowReport{
		flow: core.ExchangeFlowReport{
			SinceMs: since,
			Rows: []core.ExchangeFlowRow{
				{SenderIdentityID: &active, RecipientIdentityID: &retired, Kind: core.ExchangeFlowTalk, BucketStartMs: since, Count: 1, Bytes: 5},
				{SenderIdentityID: &active, RecipientIdentityID: &retired, Kind: core.ExchangeFlowTalk, BucketStartMs: since + core.ExchangeFlowBucketMs, Count: 2, Bytes: 7},
				{RecipientIdentityID: &active, Kind: core.ExchangeFlowReply, BucketStartMs: since, Count: 1, Bytes: 9},
			},
		},
		options: exchangeFlowOptions{windowMs: core.ExchangeFlowDefaultWindowMs, bucketMs: core.ExchangeFlowBucketMs},
		names:   map[core.IdentityID]string{active: "Ada"},
	}
	var out bytes.Buffer
	want := "Exchange flow since 2026-10-10 12:00 UTC (24h)\n" +
		"SENDER   RECIPIENT  KIND   COUNT  BYTES\n" +
		"unknown  Ada        reply  1      9\n" +
		"Ada      11111111   talk   3      12\n"
	if err := report.Human(&out); err != nil || out.String() != want {
		t.Fatalf("human output %q, err %v", &out, err)
	}
}
