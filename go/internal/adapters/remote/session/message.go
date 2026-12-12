package session

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// ErrClosed closes a binding's exchange unanswered.
var ErrClosed = errors.New("remote exchange closed")

// Operations runs one admitted application request. The foreground
// composition injects it; without one, application requests are refused.
type Operations interface {
	Append(ctx context.Context, permit *Permit) ([]byte, error)
}

// MessageService is the single signed-message receiver shared by backend
// bindings. A binding gets signed bytes or ErrClosed, never a permit or
// Core authority.
type MessageService struct {
	sessions   *Sessions
	inputLimit int
	operations Operations
}

// NewMessageService admits messages whose decoded input is at most inputLimit.
func NewMessageService(sessions *Sessions, inputLimit int, operations Operations) *MessageService {
	return &MessageService{sessions: sessions, inputLimit: inputLimit, operations: operations}
}

// InputLimit is the decoded input bound every message here is admitted under.
func (m *MessageService) InputLimit() int { return m.inputLimit }

func (m *MessageService) Append(ctx context.Context, origin *string, body []byte) ([]byte, error) {
	return m.handle(ctx, Append, origin, body)
}

// AppendMessage is Append for a message decoded within InputLimit.
func (m *MessageService) AppendMessage(ctx context.Context, origin *string, message remoteprotocol.SignedMessage) ([]byte, error) {
	permit, refusal := m.sessions.AdmitMessage(ctx, Append, origin, message)
	return m.answer(ctx, Append, permit, refusal)
}

func (m *MessageService) Subscribe(ctx context.Context, origin *string, body []byte) ([]byte, error) {
	return m.handle(ctx, Subscribe, origin, body)
}

func (m *MessageService) Ack(ctx context.Context, origin *string, body []byte) ([]byte, error) {
	return m.handle(ctx, Ack, origin, body)
}

func (m *MessageService) handle(ctx context.Context, action BindingAction, origin *string, body []byte) ([]byte, error) {
	permit, refusal := m.sessions.Admit(ctx, action, origin, body, m.inputLimit)
	return m.answer(ctx, action, permit, refusal)
}

func (m *MessageService) answer(ctx context.Context, action BindingAction, permit *Permit, refusal *Refusal) ([]byte, error) {
	if refusal != nil {
		if refusal.Signed == nil {
			return nil, ErrClosed
		}
		return refusal.Signed, nil
	}
	defer permit.Release()
	response, err := m.execute(ctx, action, permit)
	if err != nil {
		return nil, ErrClosed
	}
	return response, nil
}

func (m *MessageService) execute(ctx context.Context, action BindingAction, permit *Permit) ([]byte, error) {
	var response []byte
	var err error
	switch {
	case action == Subscribe:
		response, err = permit.subscribe(ctx)
	case action == Ack:
		response, err = permit.ack(ctx)
	case m.operations != nil:
		response, err = m.operations.Append(ctx, permit)
	default:
		err = m.refuseClosed(ctx, permit)
		if err == nil {
			response, err = permit.Response(ctx, errorPayload{Error: wireError{Code: "REMOTE_CLOSED",
				Message: "Remote application operations are not enabled."}})
		}
	}
	if err == nil {
		return response, nil
	}
	now, ok := wallNow()
	if !ok {
		return nil, err
	}
	refused := err
	if _, audit := permit.WithStore(ctx, func(store *remotestore.Store) error {
		return store.RecordRefusal(ctx, permit.Grant, permit.Message, errorCode(refused), now)
	}); audit != nil {
		refused = audit
	}
	var limit *int
	var coded *remoteprotocol.Error
	if errors.As(refused, &coded) {
		limit = coded.Limit
	}
	return permit.Response(ctx, errorPayload{Error: wireError{Code: errorCode(refused), Message: "Remote request refused.", Limit: limit}})
}

func (m *MessageService) refuseClosed(ctx context.Context, permit *Permit) error {
	now, ok := wallNow()
	if !ok {
		return remoteprotocol.StateUnavailable("clock before epoch")
	}
	_, err := permit.WithStore(ctx, func(store *remotestore.Store) error {
		return store.RecordRefusal(ctx, permit.Grant, permit.Message, "REMOTE_CLOSED", now)
	})
	return err
}
