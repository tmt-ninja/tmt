package core

import (
	"cmp"
	"errors"
	"slices"
)

const (
	ExchangeFlowBucketMs        = 30 * 60 * 1000
	ExchangeFlowDefaultWindowMs = RetentionDayMs
	ExchangeFlowMaxWindowMs     = 30 * RetentionDayMs
)

type ExchangeFlowKind string

const (
	ExchangeFlowTalk   ExchangeFlowKind = "talk"
	ExchangeFlowReply  ExchangeFlowKind = "reply"
	ExchangeFlowResult ExchangeFlowKind = "result"
	ExchangeFlowAck    ExchangeFlowKind = "ack"
)

func (k ExchangeFlowKind) Valid() bool {
	switch k {
	case ExchangeFlowTalk, ExchangeFlowReply, ExchangeFlowResult, ExchangeFlowAck:
		return true
	default:
		return false
	}
}

type ExchangeFlowRow struct {
	SenderIdentityID    *IdentityID
	RecipientIdentityID *IdentityID
	Kind                ExchangeFlowKind
	BucketStartMs       uint64
	Count               uint64
	Bytes               uint64
}

type ExchangeFlowReport struct {
	ObservedAtMs uint64
	SinceMs      uint64
	Rows         []ExchangeFlowRow
}

var ErrExchangeFlowRange = errors.New("invalid exchange flow window or bucket")
var ErrExchangeFlowOverflow = errors.New("exchange flow totals exceed the safe integer range")

func ExchangeFlowBucket(now uint64) uint64 {
	return now / ExchangeFlowBucketMs * ExchangeFlowBucketMs
}

type exchangeFlowKey struct {
	start             uint64
	sender, recipient IdentityID
	kind              ExchangeFlowKind
}

// RebucketExchangeFlow sums whole UTC storage buckets from sinceMs. A bucket
// spanning the requested window includes its partial tail in the same total.
func RebucketExchangeFlow(rows []ExchangeFlowRow, sinceMs, windowMs, bucketMs uint64) ([]ExchangeFlowRow, error) {
	if !ValidJSSafeInteger(sinceMs) || windowMs == 0 || windowMs > ExchangeFlowMaxWindowMs ||
		bucketMs == 0 || bucketMs > ExchangeFlowMaxWindowMs || bucketMs%ExchangeFlowBucketMs != 0 {
		return nil, ErrExchangeFlowRange
	}
	if bucketMs == ExchangeFlowBucketMs {
		return rows, nil
	}
	keyOf := func(row ExchangeFlowRow) exchangeFlowKey {
		return exchangeFlowKey{start: row.BucketStartMs, sender: exchangeFlowParticipant(row.SenderIdentityID),
			recipient: exchangeFlowParticipant(row.RecipientIdentityID), kind: row.Kind}
	}
	totals := make(map[exchangeFlowKey]ExchangeFlowRow)
	for _, row := range rows {
		if !ValidJSSafeInteger(row.BucketStartMs) {
			return nil, ErrExchangeFlowRange
		}
		start := sinceMs
		if bucketMs < windowMs && row.BucketStartMs > sinceMs {
			start += (row.BucketStartMs - sinceMs) / bucketMs * bucketMs
		}
		row.BucketStartMs = start
		key := keyOf(row)
		previous := totals[key]
		if row.Count > MaxJSSafeInteger-previous.Count || row.Bytes > MaxJSSafeInteger-previous.Bytes {
			return nil, ErrExchangeFlowOverflow
		}
		row.Count += previous.Count
		row.Bytes += previous.Bytes
		totals[key] = row
	}
	result := make([]ExchangeFlowRow, 0, len(totals))
	for _, row := range totals {
		result = append(result, row)
	}
	slices.SortFunc(result, func(a, b ExchangeFlowRow) int {
		first, second := keyOf(a), keyOf(b)
		return cmp.Or(cmp.Compare(first.start, second.start), cmp.Compare(first.sender, second.sender),
			cmp.Compare(first.recipient, second.recipient), cmp.Compare(first.kind, second.kind))
	})
	return result, nil
}

func exchangeFlowParticipant(id *IdentityID) IdentityID {
	if id == nil {
		return ""
	}
	return *id
}
