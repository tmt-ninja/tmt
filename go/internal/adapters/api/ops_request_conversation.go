package api

import (
	"context"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type requestConversationInput struct {
	member core.IdentityID
	since  *string
}

func (s *requestSession) respondOpsConversation(ctx context.Context, in requestConversationInput, before *storage.RequestHistoryBefore, limit, now uint64) (any, *Fault) {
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
	if person.ID == in.member {
		return nil, invalid()
	}
	query := storage.ConversationHistoryQuery{Viewer: person.ID, Member: in.member, Before: before, Limit: limit}
	if in.since != nil {
		query.Since = decodeConversationPosition(person.ID, in.member, *in.since)
	}
	page, err := s.store.ReadConversationHistory(ctx, query, now)
	if err != nil {
		return nil, unavailable()
	}
	return conversationHistoryDocument(person.ID, in, page), nil
}

func conversationTag(viewer, member core.IdentityID) string {
	return historyPositionTag("tmt-conversation-position-v1", string(viewer)+"\n"+string(member))
}

func encodeConversationPosition(tag string, pos storage.ConversationPosition) string {
	return "c1-" + tag + "-" + strconv.FormatUint(pos.Viewer, 16) + "-" +
		strconv.FormatUint(pos.Member, 16) + "-" + strconv.FormatUint(pos.Retained, 16)
}

func decodeConversationPosition(viewer, member core.IdentityID, text string) *storage.ConversationPosition {
	values := strings.Split(text, "-")
	if len(values) != 5 || values[0] != "c1" || values[1] != conversationTag(viewer, member) {
		return nil
	}
	var pos storage.ConversationPosition
	for index, dest := range []*uint64{&pos.Viewer, &pos.Member, &pos.Retained} {
		value, err := strconv.ParseUint(values[index+2], 16, 64)
		if err != nil || !core.ValidJSSafeInteger(value) {
			return nil
		}
		*dest = value
	}
	return &pos
}

// conversationItemKeys is native encode_conversation_page's item key list.
var conversationItemKeys = []string{"requestId", "parentRequestId", "recipientId", "sender", "kind", "origin",
	"preparedAtMs", "delivery", "messageState", "final"}

// conversationHistoryDocument is native encode_conversation_page.
func conversationHistoryDocument(viewer core.IdentityID, in requestConversationInput, page storage.ConversationHistoryPage) orderedObject {
	tag := conversationTag(viewer, in.member)
	items := make([]orderedObject, 0, len(page.Items))
	for _, item := range page.Items {
		full := historyRowDocument(item.RequestHistoryItem, nil, 0, true)
		row := make(orderedObject, 0, len(conversationItemKeys)+8)
		for _, key := range conversationItemKeys {
			row = append(row, orderedField{key, full.get(key)})
		}
		if item.KeepReply != "" {
			row = append(row, orderedField{"keepReply", item.KeepReply})
		}
		for _, key := range []string{"preview", "replyCount", "responsePreview", "previewTruncated"} {
			row = append(row, orderedField{key, full.get(key)})
		}
		direction := "fromMember"
		if sender := item.Summary.Attempt.Originator.IdentityID; sender != nil && *sender == viewer {
			direction = "toMember"
		}
		row = append(row, orderedField{"direction", direction},
			orderedField{"changePosition", encodeConversationPosition(tag, item.Position)})
		if capture := item.Passthrough; capture != nil && capture.Answer != nil && capture.Answer.ResponseSequence != nil {
			row = append(row, orderedField{"responseId", "rsp_" + strconv.FormatUint(*capture.Answer.ResponseSequence, 10)})
		}
		items = append(items, row)
	}
	doc := orderedObject{
		{"viewerId", viewer}, {"member", page.Member}, {"items", items},
		{"nextBefore", historyCursorDocument(page.NextBefore, "preparedAtMs")},
		{"changePosition", encodeConversationPosition(tag, page.Position)},
	}
	if in.since != nil {
		var changed any = "unknown"
		if page.ChangedSince != nil {
			changed = page.ChangedSince
		}
		doc.set("changedSince", changed)
	}
	return doc
}
