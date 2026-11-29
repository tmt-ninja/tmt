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
}
