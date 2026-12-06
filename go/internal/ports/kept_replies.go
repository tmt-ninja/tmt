package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// KeptReplyStore operates on pins owned by the exact configured person.
type KeptReplyStore interface {
	ListKeptReplies(ctx context.Context, owner core.IdentityID, member *core.IdentityID, before *core.KeptReplyCursor, limit uint32) (core.KeptReplyPage, error)
	ReadKeptReply(ctx context.Context, owner core.IdentityID, key string) (*core.KeptReplyDetail, error)
	RemoveKeptReply(ctx context.Context, owner core.IdentityID, key string) (bool, error)
	// AddKeptReply keeps an existing request answer or terminal final by its kept key, in
	// one immediate transaction, under the owner's 64-reply budget (native add_kept_reply).
	AddKeptReply(ctx context.Context, owner core.IdentityID, key string, nowMs uint64) (core.KeptReplyAdd, error)
}
