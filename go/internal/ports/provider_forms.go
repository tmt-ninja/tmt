package ports

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// ProviderFormStore reads native recorded forms and admits at most one answer.
type ProviderFormStore interface {
	ProviderForms(ctx context.Context, identity *core.IdentityID) ([]core.StoredProviderForm, error)
	ProviderForm(ctx context.Context, formID string) (*core.StoredProviderForm, error)
	MarkProviderFormSent(ctx context.Context, formID string, nowMs uint64) (bool, error)
}
