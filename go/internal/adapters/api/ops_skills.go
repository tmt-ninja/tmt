//go:build darwin || linux

package api

import (
	"context"
	"encoding/hex"
	"encoding/json/jsontext"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const opsSkillsList = "skills.list"

func (s *requestSession) respondOpsSkillsList(ctx context.Context, raw jsontext.Value) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
		IfStamp    *string         `json:"ifStamp"`
	}
	if !decodeObject(raw, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	if input.IfStamp != nil {
		if len(*input.IfStamp) != 64 {
			return nil, invalid()
		}
		if _, err := hex.DecodeString(*input.IfStamp); err != nil {
			return nil, invalid()
		}
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	identity, binding, driver, err := s.store.ReadSkillTarget(ctx, input.IdentityID)
	if err != nil {
		return nil, unavailable()
	}
	var name *string
	var directory string
	if driver != nil {
		name = new(string(*driver))
		if identity != nil && binding != nil && (*driver == core.DriverClaude || *driver == core.DriverCodex) {
			directory = observeSkillsDirectory(ctx, s.root, *identity, *binding)
		}
	}
	result, err := skills.Inventory(s.root.Dir, name, directory, input.IfStamp, func() uint64 {
		return uint64(time.Now().UnixMilli())
	})
	if err != nil {
		return nil, unavailable()
	}
	return result, nil
}
