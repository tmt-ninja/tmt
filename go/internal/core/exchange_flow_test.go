package core

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func TestRebucketExchangeFlowUsesNativeAnchorsAndOrder(t *testing.T) {
	sender, recipient := IdentityID("a"), IdentityID("r")
	row := func(from *IdentityID, kind ExchangeFlowKind, slot, count, size uint64) ExchangeFlowRow {
		return ExchangeFlowRow{SenderIdentityID: from, RecipientIdentityID: &recipient, Kind: kind,
			BucketStartMs: slot, Count: count, Bytes: size}
	}
	const bucket, since = ExchangeFlowBucketMs, 100 * ExchangeFlowBucketMs
	rows := []ExchangeFlowRow{
		row(nil, ExchangeFlowTalk, since, 1, 10),
		row(&sender, ExchangeFlowTalk, since, 1, 5),
		row(&sender, ExchangeFlowTalk, since+bucket, 2, 7),
		row(&sender, ExchangeFlowAck, since+bucket, 4, 0),
		row(&sender, ExchangeFlowTalk, since+2*bucket, 8, 1),
		row(&sender, ExchangeFlowTalk, since+4*bucket, 16, 2),
	}
	before := slices.Clone(rows)
	const window = 4 * bucket
	if raw, err := RebucketExchangeFlow(rows, since, window, bucket); err != nil || !reflect.DeepEqual(raw, rows) {
		t.Fatalf("native resolution = %+v, %v", raw, err)
	}
	hour, err := RebucketExchangeFlow(rows, since, window, 2*bucket)
	wantHour := []ExchangeFlowRow{
		row(nil, ExchangeFlowTalk, since, 1, 10),
		row(&sender, ExchangeFlowAck, since, 4, 0),
		row(&sender, ExchangeFlowTalk, since, 3, 12),
		row(&sender, ExchangeFlowTalk, since+2*bucket, 8, 1),
		row(&sender, ExchangeFlowTalk, since+4*bucket, 16, 2),
	}
	if err != nil || !reflect.DeepEqual(hour, wantHour) {
		t.Fatalf("hourly rows = %+v, %v", hour, err)
	}
	wantWhole := []ExchangeFlowRow{
		row(nil, ExchangeFlowTalk, since, 1, 10),
		row(&sender, ExchangeFlowAck, since, 4, 0),
		row(&sender, ExchangeFlowTalk, since, 27, 15),
	}
	for _, width := range []uint64{window, ExchangeFlowMaxWindowMs} {
		got, err := RebucketExchangeFlow(rows, since, window, width)
		if err != nil || !reflect.DeepEqual(got, wantWhole) {
			t.Fatalf("whole-window rows = %+v, %v", got, err)
		}
	}
	if !reflect.DeepEqual(rows, before) {
		t.Fatal("rebucketing changed the input rows")
	}
}

func TestRebucketExchangeFlowRefusesUnsafeTotalsAndInvalidWidths(t *testing.T) {
	rows := []ExchangeFlowRow{
		{Kind: ExchangeFlowReply, Count: MaxJSSafeInteger},
		{Kind: ExchangeFlowReply, BucketStartMs: ExchangeFlowBucketMs, Count: 1},
	}
	const window = 2 * ExchangeFlowBucketMs
	if _, err := RebucketExchangeFlow(rows, 0, window, window); !errors.Is(err, ErrExchangeFlowOverflow) {
		t.Fatalf("unsafe count = %v", err)
	}
	rows[0].Count, rows[0].Bytes, rows[1].Bytes = 1, MaxJSSafeInteger, 1
	if _, err := RebucketExchangeFlow(rows, 0, window, window); !errors.Is(err, ErrExchangeFlowOverflow) {
		t.Fatalf("unsafe bytes = %v", err)
	}
	for _, width := range []uint64{0, 1, ExchangeFlowBucketMs + 1, ExchangeFlowMaxWindowMs + ExchangeFlowBucketMs} {
		if _, err := RebucketExchangeFlow(rows, 0, window, width); !errors.Is(err, ErrExchangeFlowRange) {
			t.Fatalf("bad width %d = %v", width, err)
		}
	}
}
