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

func conversationHistoryDocument(viewer core.IdentityID, in requestConversationInput, page storage.ConversationHistoryPage) map[string]any {
	tag := conversationTag(viewer, in.member)
	items := make([]map[string]any, 0, len(page.Items))
	for _, item := range page.Items {
		row := historyRowDocument(item.RequestHistoryItem, true)
		for _, key := range []string{"roomId", "recipientAcknowledged", "mode", "urgent", "digestKind", "passthrough"} {
			delete(row, key)
		}
		direction := "fromMember"
		if sender := item.Summary.Attempt.Originator.IdentityID; sender != nil && *sender == viewer {
			direction = "toMember"
		}
		if item.KeepReply != "" {
			row["keepReply"] = item.KeepReply
		}
		row["direction"] = direction
		row["changePosition"] = encodeConversationPosition(tag, item.Position)
		if capture := item.Passthrough; capture != nil && capture.Answer != nil && capture.Answer.ResponseSequence != nil {
			row["responseId"] = "rsp_" + strconv.FormatUint(*capture.Answer.ResponseSequence, 10)
		}
		items = append(items, row)
	}
	doc := map[string]any{
		"viewerId": viewer, "member": page.Member, "items": items,
		"changePosition": encodeConversationPosition(tag, page.Position),
		"nextBefore":     historyCursorDocument(page.NextBefore, "preparedAtMs"),
	}
	if in.since != nil {
		doc["changedSince"] = "unknown"
		if page.ChangedSince != nil {
			doc["changedSince"] = page.ChangedSince
		}
	}
	return doc
}
