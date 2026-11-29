package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// RoomDispatcher atomically enqueues a frozen room audience and its receipt.
type RoomDispatcher interface {
	DispatchRoom(context.Context, core.RoomDispatchInput) (core.DispatchReceipt, error)
}

// DirectDispatcher atomically accepts one request from a saved identity.
type DirectDispatcher interface {
	ReadDispatchReceipt(context.Context, core.DispatchOperationID) (*core.DispatchReceipt, error)
	DispatchDirect(context.Context, core.DirectDispatchInput) (core.DirectDispatchResult, error)
}

// DispatchCreator commits a normalized native operation and its immutable receipt.
type DispatchCreator interface {
	DispatchCreate(ctx context.Context, input core.DispatchInput, retentionDays uint64) (receipt core.DispatchReceipt, created bool, err error)
}
