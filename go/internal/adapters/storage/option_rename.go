//go:build (darwin || linux) && nativecompat && !trial

package storage

import (
	"context"
	"errors"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// OptionRenameBinding freezes the complete recorded identity and binding for
// the one-release tmux cutover.
type OptionRenameBinding struct {
	Identity core.Identity
	Binding  core.Binding
}

// ListOptionRenameBindings reads active tmux bindings in canonical name order.
func (s *Storage) ListOptionRenameBindings(ctx context.Context) ([]OptionRenameBinding, error) {
	var entries []OptionRenameBinding
	err := s.readOptionRenameBindings(ctx, func(r records) error {
		bindings, err := r.Bindings().List()
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			if binding.Server.Host != "tmux" {
				continue
			}
			identity, err := r.Identities().FindByID(binding.IdentityID)
			if err != nil {
				return err
			}
			if identity == nil {
				return errors.New("no active identity for recorded binding")
			}
			// Native binding_entries does not project the auto-named flag.
			identity.AutoNamed = false
			entries = append(entries, OptionRenameBinding{Identity: *identity, Binding: binding})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// VerifyOptionRenameBinding rechecks ownership and both reservation indexes.
func (s *Storage) VerifyOptionRenameBinding(ctx context.Context, expected OptionRenameBinding) (bool, error) {
	verified := false
	err := s.readOptionRenameBindings(ctx, func(r records) error {
		identity, err := r.Identities().FindByID(expected.Identity.ID)
		if err != nil || identity == nil {
			return err
		}
		identity.AutoNamed = false
		if *identity != expected.Identity {
			return err
		}
		bindings := r.Bindings()
		binding, err := bindings.FindByIdentity(expected.Identity.ID)
		if err != nil || !reflect.DeepEqual(binding, &expected.Binding) {
			return err
		}
		reservation, err := bindings.FindReservationByIdentity(expected.Identity.ID)
		if err != nil || reservation != nil {
			return err
		}
		reservation, err = bindings.FindReservationByEndpoint(expected.Binding.EndpointKey())
		verified = err == nil && reservation == nil
		return err
	})
	return err == nil && verified, err
}

func (s *Storage) readOptionRenameBindings(ctx context.Context, read func(records) error) error {
	// Native with_binding_transaction fences these reads with BEGIN IMMEDIATE.
	// Keep SQL mutation disabled on the records passed to the cutover.
	return transactOn(ctx, s.db.BeginTx, false, func(r records) error {
		r.readOnly = true
		return read(r)
	})
}
