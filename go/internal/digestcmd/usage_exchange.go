package digestcmd

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type UsageLabel struct {
	ID      string  `json:"id"`
	Name    *string `json:"name"`
	Retired bool    `json:"retired"`
}

type ExchangeVolume struct {
	Count uint64 `json:"count"`
	Bytes uint64 `json:"bytes"`
}

type exchangeParticipant struct {
	ID      *string `json:"id"`
	Name    *string `json:"name"`
	Retired bool    `json:"retired"`
}

type exchangePair struct {
	ExchangeVolume
	Sender    exchangeParticipant `json:"sender"`
	Recipient exchangeParticipant `json:"recipient"`
	Kind      string              `json:"kind"`
}

type exchangeRank struct {
	ExchangeVolume
	Participant exchangeParticipant `json:"participant"`
}

type exchangeReport struct {
	Since       json.RawMessage `json:"sinceMs"`
	Observed    json.RawMessage `json:"observedAtMs"`
	Pairs       []exchangePair  `json:"pairs"`
	BySender    []exchangeRank  `json:"bySender"`
	ByRecipient []exchangeRank  `json:"byRecipient"`
}

type flowInput struct {
	Since    json.RawMessage `json:"sinceMs"`
	Observed json.RawMessage `json:"observedAtMs"`
	Rows     []struct {
		Sender    *string `json:"senderIdentityId"`
		Recipient *string `json:"recipientIdentityId"`
		Kind      string  `json:"kind"`
		Count     *uint64 `json:"count"`
		Bytes     *uint64 `json:"bytes"`
	} `json:"rows"`
}

func readFlow(input []byte) (*flowInput, *operationError) {
	var flow flowInput
	if json.Unmarshal(input, &flow) != nil || flow.Rows == nil {
		return nil, invalidUsage("exchange flow")
	}
	return &flow, nil
}

type flowSide struct {
	ID    string
	Known bool
}

func flowIdentity(id *string) flowSide {
	if id == nil {
		return flowSide{}
	}
	return flowSide{*id, true}
}

func compareFlowSide(a, b flowSide) int {
	switch {
	case a.Known && !b.Known:
		return 1
	case !a.Known && b.Known:
		return -1
	default:
		return cmp.Compare(a.ID, b.ID)
	}
}

func exchangeSide(key flowSide, labels map[string]UsageLabel) exchangeParticipant {
	if !key.Known {
		return exchangeParticipant{}
	}
	label := labels[key.ID]
	return exchangeParticipant{&key.ID, label.Name, label.Retired}
}

func (flow *flowInput) outsiders(labels map[string]UsageLabel) []string {
	ids := map[string]bool{}
	for _, row := range flow.Rows {
		for _, id := range []*string{row.Sender, row.Recipient} {
			if id != nil {
				if _, listed := labels[*id]; !listed {
					ids[*id] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(ids))
}

func addFlowVolume[K comparable](volumes map[K]ExchangeVolume, key K, count, bytes uint64) bool {
	total := volumes[key]
	total.Count += count
	total.Bytes += bytes
	volumes[key] = total
	return core.ValidJSSafeInteger(total.Count) && core.ValidJSSafeInteger(total.Bytes)
}

func rankFlow(volumes map[flowSide]ExchangeVolume, labels map[string]UsageLabel) []exchangeRank {
	keys := slices.SortedFunc(maps.Keys(volumes), func(a, b flowSide) int {
		if rank := cmp.Compare(volumes[b].Count, volumes[a].Count); rank != 0 {
			return rank
		}
		return compareFlowSide(a, b)
	})
	result := make([]exchangeRank, 0, len(keys))
	for _, key := range keys {
		result = append(result, exchangeRank{volumes[key], exchangeSide(key, labels)})
	}
	return result
}

func (flow *flowInput) report(labels map[string]UsageLabel) (*exchangeReport, *operationError) {
	type pairKey struct {
		Sender, Recipient flowSide
		Kind              string
	}
	pairs := map[pairKey]ExchangeVolume{}
	senders, recipients := map[flowSide]ExchangeVolume{}, map[flowSide]ExchangeVolume{}
	for _, row := range flow.Rows {
		if row.Count == nil || row.Bytes == nil || !core.ValidJSSafeInteger(*row.Count) || !core.ValidJSSafeInteger(*row.Bytes) ||
			!slices.Contains([]string{"talk", "reply", "result", "ack"}, row.Kind) {
			return nil, invalidUsage("exchange flow")
		}
		sender, recipient := flowIdentity(row.Sender), flowIdentity(row.Recipient)
		if !addFlowVolume(pairs, pairKey{sender, recipient, row.Kind}, *row.Count, *row.Bytes) ||
			!addFlowVolume(senders, sender, *row.Count, *row.Bytes) ||
			!addFlowVolume(recipients, recipient, *row.Count, *row.Bytes) {
			return nil, invalidUsage("exchange flow total")
		}
	}
	keys := slices.SortedFunc(maps.Keys(pairs), func(a, b pairKey) int {
		if comparison := compareFlowSide(a.Sender, b.Sender); comparison != 0 {
			return comparison
		}
		if comparison := compareFlowSide(a.Recipient, b.Recipient); comparison != 0 {
			return comparison
		}
		return cmp.Compare(a.Kind, b.Kind)
	})
	result := &exchangeReport{Since: flow.Since, Observed: flow.Observed, Pairs: make([]exchangePair, 0, len(keys)),
		BySender: rankFlow(senders, labels), ByRecipient: rankFlow(recipients, labels)}
	for _, key := range keys {
		result.Pairs = append(result.Pairs, exchangePair{pairs[key], exchangeSide(key.Sender, labels),
			exchangeSide(key.Recipient, labels), key.Kind})
	}
	return result, nil
}

func invalidUsage(part string) *operationError {
	return &operationError{"CORE_RESPONSE_INVALID", "Core returned an invalid " + part}
}
