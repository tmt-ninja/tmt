package api

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	opsIdentityMetadataApply = "identity.meta.apply"
	opsIdentityRename        = "identity.rename"
)

func (s *requestSession) respondIdentityMetadataApply(ctx context.Context, raw jsontext.Value) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
		Changes    jsontext.Value  `json:"changes"`
	}
	if !decodeObject(raw, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	changes, err := DecodeIdentityMetadataChanges(input.Changes)
	if err != nil {
		return nil, invalid()
	}
	if core.ChangesUserMark(changes) && !s.calledByPerson(ctx) {
		return nil, &Fault{Code: core.HumanRequired, Message: core.UserMarkRefused}
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	var result core.MetadataApplyResult
	err = s.store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		result, err = tx.Identities().ApplyMetadata(input.IdentityID, changes)
		return err
	})
	switch {
	case errors.Is(err, core.ErrIdentityInactive):
		return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
	case errors.Is(err, core.ErrMetadataEntryLimit):
		return nil, &Fault{Code: "IDENTITY_METADATA_INVALID", Message: "An identity may have at most 64 metadata entries."}
	case err != nil:
		return nil, unavailable()
	case len(result.Conflicts) != 0:
		return nil, &Fault{Code: "METADATA_CONFLICT",
			Message: "Metadata expectations did not match current values; no changes were applied.", Current: result.Conflicts}
	}
	return orderedObject{{"identityId", input.IdentityID}, {"changed", result.Changed}}, nil
}

func (s *requestSession) respondIdentityRename(ctx context.Context, raw jsontext.Value, now uint64) (any, *Fault) {
	var input struct {
		IdentityID   core.IdentityID `json:"identityId"`
		ExpectedName *string         `json:"expectedName"`
		Name         *string         `json:"name"`
	}
	if !decodeObject(raw, &input) || !validOpsReferenceID(string(input.IdentityID)) || input.ExpectedName == nil || input.Name == nil {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	next, err := core.ValidateName(*input.Name)
	if err != nil {
		return nil, &Fault{Code: "INVALID_NAME", Message: err.Error()}
	}
	return s.renameIdentity(ctx, input.IdentityID, *input.ExpectedName, next, now)
}

func (s *requestSession) renameIdentity(ctx context.Context, id core.IdentityID, expected string,
	next core.ValidatedName, now uint64,
) (any, *Fault) {
	// Native api/identities.rs rename order: outcome, identityId, name, changed.
	result := orderedObject{{"outcome", "not-found"}, {"identityId", id}}
	err := s.store.Write(ctx, func(tx ports.StoreTx) error {
		repo := tx.Identities()
		current, err := repo.FindByID(id)
		if err != nil || current == nil {
			return err
		}
		if string(current.Name) != expected {
			result.set("outcome", "conflict")
			result.set("name", current.Name)
			return nil
		}
		if next.DisplayName() != current.Name {
			metadata, err := repo.ReadMetadata(id)
			if err != nil {
				return err
			}
			if metadata[core.UserMark] == "true" && !s.calledByPerson(ctx) {
				return &Fault{Code: core.HumanRequired, Message: core.UserNameRefused}
			}
		}
		renamed, err := storage.RenameIdentity(repo, *current, next, now)
		if err != nil {
			return err
		}
		if renamed == nil {
			return errors.New("identity changed during rename")
		}
		result.set("outcome", "applied")
		result.set("name", renamed.Name)
		result.set("changed", renamed.Name != current.Name)
		return nil
	})
	if errors.Is(err, storage.ErrIdentityNameTaken) {
		return nil, &Fault{Code: "NAME_ALREADY_ACTIVE", Message: fmt.Sprintf("Another identity is already named '%s'.", next.DisplayName())}
	}
	var fault *Fault
	if errors.As(err, &fault) {
		return nil, fault
	}
	if err != nil {
		return nil, unavailable()
	}
	return result, nil
}

func (s *requestSession) calledByPerson(ctx context.Context) bool {
	return s.isPerson != nil && s.isPerson(ctx)
}
