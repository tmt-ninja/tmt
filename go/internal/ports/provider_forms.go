package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ProviderFormStore records and reads native forms and admits at most one answer.
type ProviderFormStore interface {
	RecordProviderForm(ctx context.Context, observation ProviderFormObservation) (string, error)
	ProviderForms(ctx context.Context, identity *core.IdentityID) ([]core.StoredProviderForm, error)
	ProviderForm(ctx context.Context, formID string) (*core.StoredProviderForm, error)
	MarkProviderFormSent(ctx context.Context, formID string, nowMs uint64) (bool, error)
}

// ProviderFormObservation records a form for an already-admitted waiting
// period. ToolUseID is durable correlation, outside the public form shape.
type ProviderFormObservation struct {
	BindingID       core.BindingID
	IdentityID      core.IdentityID
	Session         string
	Form            core.ProviderForm
	ToolUseID       *string
	ProviderVersion *string
	WaitingSinceMs  uint64
	OpenedAtMs      uint64
}
