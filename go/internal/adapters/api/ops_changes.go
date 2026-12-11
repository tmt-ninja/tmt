package api

import "context"

const opsChangesCursor = "changes.cursor"

type opsChangeCursorDocument struct {
	Cursor uint64 `json:"cursor"`
	Usage  uint64 `json:"usage"`
}

func (s *requestSession) respondOpsChanges(ctx context.Context, request Request) (any, *Fault) {
	if !emptyObject(request.Input) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	cursor, usage, err := s.store.ReadChangeCursors(ctx)
	if err != nil {
		return nil, unavailable()
	}
	return opsChangeCursorDocument{Cursor: cursor, Usage: usage}, nil
}
