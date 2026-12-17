package api

import (
	"context"
	"encoding/json/jsontext"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	opsKeptList   = "keptReplies.list"
	opsKeptShow   = "keptReplies.show"
	opsKeptRemove = "keptReplies.remove"
	opsKeptAdd    = "keptReplies.add"
)

type opsKeptInput struct {
	member *core.IdentityID
	before *core.KeptReplyCursor
	limit  uint32
	key    string
}

func (s *requestSession) respondOpsKept(ctx context.Context, request Request) (any, *Fault) {
	input, ok := decodeOpsKept(request.Operation, request.Input)
	if !ok {
		return nil, invalid()
	}
	setting, fault := s.opsPersonSetting()
	if fault != nil {
		return nil, fault
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	person, err := ReadConfiguredPerson(ctx, s.store, setting)
	if err != nil || person == nil {
		return nil, unavailable()
	}
	switch request.Operation {
	case opsKeptList:
		page, err := s.store.ListKeptReplies(ctx, person.ID, input.member, input.before, input.limit)
		if err != nil {
			return nil, unavailable()
		}
		return opsKeptPageDocument(page), nil
	case opsKeptShow:
		detail, err := s.store.ReadKeptReply(ctx, person.ID, input.key)
		if err != nil {
			return nil, unavailable()
		}
		if detail != nil {
			// Field order follows native storage/requests/kept.rs show_kept_reply.
			return struct {
				Key       string `json:"key"`
				MemberID  any    `json:"memberId"`
				Source    any    `json:"source"`
				AtMs      uint64 `json:"atMs"`
				Text      string `json:"text"`
				Truncated bool   `json:"truncated"`
			}{detail.Key, detail.MemberID, detail.Source, detail.AtMs, detail.Text, detail.Truncated}, nil
		}
	case opsKeptAdd:
		// Native api/requests.rs KeptOperation::Add (#7071).
		added, err := s.store.AddKeptReply(ctx, person.ID, input.key, uint64(time.Now().UnixMilli()))
		if err != nil {
			return nil, unavailable()
		}
		switch added.Outcome {
		case core.KeptReplyAdded:
			item := added.Item
			return opsKeptItem{item.Key, item.MemberID, item.Source, item.AtMs, item.Excerpt}, nil
		case core.KeptReplyAddNotYours:
			if strings.HasPrefix(input.key, "msg_") {
				return nil, &Fault{Code: "KEPT_REPLY_NOT_YOURS", Message: "You can only keep your own sent messages."}
			}
			return nil, &Fault{Code: "KEPT_REPLY_NOT_YOURS", Message: "This reply answers a message someone else sent."}
		case core.KeptReplyAddNoAnswer:
			return nil, &Fault{Code: "KEPT_REPLY_NO_ANSWER", Message: "This message has no answer to keep yet."}
		case core.KeptReplyAddFull:
			return nil, &Fault{Code: "KEEP_REPLY_LIMIT",
				Message: "Kept replies are full. Remove a kept reply before marking another."}
		}
	case opsKeptRemove:
		removed, err := s.store.RemoveKeptReply(ctx, person.ID, input.key)
		if err != nil {
			return nil, unavailable()
		}
		if removed {
			return map[string]any{"key": input.key, "removed": true}, nil
		}
	}
	return nil, &Fault{Code: "KEPT_REPLY_NOT_FOUND", Message: "This kept reply is no longer available."}
}

// opsKeptItem follows native storage/requests/kept.rs list_kept_replies.
type opsKeptItem struct {
	Key      string `json:"key"`
	MemberID any    `json:"memberId"`
	Source   any    `json:"source"`
	AtMs     uint64 `json:"atMs"`
	Excerpt  string `json:"excerpt"`
}

func opsKeptPageDocument(page core.KeptReplyPage) map[string]any {
	items := make([]opsKeptItem, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, opsKeptItem{item.Key, item.MemberID, item.Source, item.AtMs, item.Excerpt})
	}
	var cursor any
	if page.NextBefore != nil {
		cursor = map[string]any{"atMs": page.NextBefore.AtMs, "key": page.NextBefore.Key}
	}
	return map[string]any{"items": items, "nextBefore": cursor}
}

func decodeOpsKept(operation string, raw jsontext.Value) (opsKeptInput, bool) {
	switch operation {
	case opsKeptList:
		var wire struct {
			Member *core.IdentityID `json:"memberId"`
			Before *struct {
				AtMs uint64 `json:"atMs"`
				Key  string `json:"key"`
			} `json:"before"`
			Limit *uint32 `json:"limit"`
		}
		if !decodeObject(raw, &wire) || wire.Member != nil && !validOpsReferenceID(string(*wire.Member)) {
			return opsKeptInput{}, false
		}
		result := opsKeptInput{member: wire.Member, limit: 32}
		if wire.Limit != nil {
			if *wire.Limit == 0 || *wire.Limit > 64 {
				return opsKeptInput{}, false
			}
			result.limit = *wire.Limit
		}
		if wire.Before != nil {
			if wire.Before.AtMs == 0 || !core.ValidJSSafeInteger(wire.Before.AtMs) || !validOpsKeptKey(wire.Before.Key) {
				return opsKeptInput{}, false
			}
			result.before = &core.KeptReplyCursor{AtMs: wire.Before.AtMs, Key: wire.Before.Key}
		}
		return result, true
	case opsKeptShow, opsKeptRemove, opsKeptAdd:
		var wire struct {
			Key string `json:"key"`
		}
		if !decodeObject(raw, &wire) || !validOpsKeptKey(wire.Key) {
			return opsKeptInput{}, false
		}
		return opsKeptInput{key: wire.Key}, true
	default:
		return opsKeptInput{}, false
	}
}

func validOpsKeptKey(key string) bool {
	if id, ok := strings.CutPrefix(strings.TrimPrefix(key, "msg_"), "req_"); ok {
		return validOpsReferenceID(id)
	}
	digits, ok := strings.CutPrefix(key, "rsp_")
	if !ok {
		return false
	}
	value, err := strconv.ParseUint(digits, 10, 64)
	return err == nil && value != 0 && core.ValidJSSafeInteger(value) &&
		strconv.FormatUint(value, 10) == digits
}
