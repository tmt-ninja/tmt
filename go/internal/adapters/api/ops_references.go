package api

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const opsReferencesResolve = "references.resolve"
const opsReferenceLimit = 256

type opsReferencesInput struct {
	IdentityIDs []core.IdentityID `json:"identityIds"`
	RoomIDs     []core.RoomID     `json:"roomIds"`
}

type opsIdentityReference struct {
	ID       core.IdentityID `json:"id"`
	Found    bool            `json:"found"`
	Name     *core.Name      `json:"name,omitempty"`
	Lifetime *core.Lifetime  `json:"lifetime,omitempty"`
	Retired  *bool           `json:"retired,omitempty"`
}

type opsRoomReference struct {
	ID      core.RoomID `json:"id"`
	Found   bool        `json:"found"`
	Retired *bool       `json:"retired,omitempty"`
}

type opsReferencesDocument struct {
	Identities []opsIdentityReference `json:"identities"`
	Rooms      []opsRoomReference     `json:"rooms"`
}

func (s *requestSession) respondOpsReferences(ctx context.Context, request Request) (any, *Fault) {
	input := opsReferencesInput{IdentityIDs: []core.IdentityID{}, RoomIDs: []core.RoomID{}}
	if !decodeObject(request.Input, &input) || input.IdentityIDs == nil || input.RoomIDs == nil ||
		len(input.IdentityIDs)+len(input.RoomIDs) > opsReferenceLimit {
		return nil, invalid()
	}
	for _, id := range input.IdentityIDs {
		if !validOpsReferenceID(string(id)) {
			return nil, invalid()
		}
	}
	for _, id := range input.RoomIDs {
		if !validOpsReferenceID(string(id)) {
			return nil, invalid()
		}
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	return readOpsReferences(ctx, s.store, input)
}

func validOpsReferenceID(id string) bool {
	return core.ValidUUID(id) && id != "00000000-0000-0000-0000-000000000000"
}

func readOpsReferences(ctx context.Context, store ports.Store, input opsReferencesInput) (opsReferencesDocument, *Fault) {
	result := opsReferencesDocument{
		Identities: make([]opsIdentityReference, 0, len(input.IdentityIDs)),
		Rooms:      make([]opsRoomReference, 0, len(input.RoomIDs)),
	}
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		for _, id := range input.IdentityIDs {
			identity, retired, err := tx.Identities().FindHistoricalIdentity(id)
			if err != nil {
				return err
			}
			entry := opsIdentityReference{ID: id}
			if identity != nil {
				entry.Found, entry.Name, entry.Lifetime, entry.Retired = true, &identity.Name, &identity.Lifetime, &retired
			}
			result.Identities = append(result.Identities, entry)
		}
		for _, id := range input.RoomIDs {
			room, err := tx.Rooms().FindHistorical(id)
			if err != nil {
				var failure *core.RoomFailure
				if !errors.As(err, &failure) || failure.Code != "ROOM_INVALID" {
					return err
				}
			}
			entry := opsRoomReference{ID: id}
			if room != nil {
				entry.Found, entry.Retired = true, &room.Retired
			}
			result.Rooms = append(result.Rooms, entry)
		}
		return nil
	})
	if err != nil {
		return opsReferencesDocument{}, unavailable()
	}
	return result, nil
}
