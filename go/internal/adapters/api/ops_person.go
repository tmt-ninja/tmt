package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/user"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	opsUserIdentity = "user.identity"
	opsUserPerson   = "user.person"
)

type opsPersonDocument struct {
	ID   core.IdentityID `json:"identityId"`
	Name core.Name       `json:"name"`
}

type opsUserDocument struct {
	opsPersonDocument
	Created     bool      `json:"created"`
	RenamedFrom core.Name `json:"renamedFrom,omitempty"`
}

func opsLoginName() string {
	account, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return ""
	}
	return account.Username
}

func opsWantedPerson(setting, login string) (core.ValidatedName, *Fault) {
	wanted := setting
	if wanted == "" {
		wanted = strings.TrimSpace(login)
	}
	if wanted == "" {
		return core.ValidatedName{}, &Fault{Code: "USER_NAME_UNAVAILABLE",
			Message: "No user name: the OS login name could not be read. Set one with tmt config set user.name <name>."}
	}
	name, err := core.ValidateName(wanted)
	if err != nil {
		return core.ValidatedName{}, &Fault{Code: "USER_NAME_INVALID",
			Message: "The OS login name is not a name an identity may take. Set one with tmt config set user.name <name>."}
	}
	return name, nil
}

func opsPersonBesideAgent(name core.ValidatedName) (core.ValidatedName, error) {
	const suffix = "-user"
	base := []rune(name.DisplayName())
	return core.ValidateName(string(base[:min(len(base), core.NameLimit-len(suffix))]) + suffix)
}

// ReadConfiguredPerson finds the existing marked person without creating an
// identity or changing metadata. An invalid or unavailable name selects nobody.
func ReadConfiguredPerson(ctx context.Context, store ports.Store, setting string) (*core.Identity, error) {
	login := ""
	if setting == "" {
		login = opsLoginName()
	}
	wanted, fault := opsWantedPerson(setting, login)
	if fault != nil {
		return nil, nil
	}
	beside, err := opsPersonBesideAgent(wanted)
	if err != nil {
		return nil, err
	}
	var result *core.Identity
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		identities := tx.Identities()
		for _, name := range []core.ValidatedName{wanted, beside} {
			identity, err := identities.FindByCanonicalName(name.CanonicalName())
			if err != nil {
				return err
			}
			if identity == nil {
				continue
			}
			metadata, err := identities.ReadMetadata(identity.ID)
			if err != nil {
				return err
			}
			if metadata["user"] == "true" {
				result = identity
				break
			}
		}
		return nil
	})
	return result, err
}

func resolveOpsUser(ctx context.Context, store ports.Store, wanted core.ValidatedName, now uint64) (opsUserDocument, *Fault) {
	var result opsUserDocument
	err := store.Write(ctx, func(tx ports.StoreTx) error {
		identity, name, err := selectOpsUserName(tx, wanted)
		if err != nil {
			return err
		}
		if name.DisplayName() != wanted.DisplayName() {
			result.RenamedFrom = wanted.DisplayName()
		}
		identities := tx.Identities()
		if identity != nil {
			result.opsPersonDocument = opsPersonDocument{ID: identity.ID, Name: identity.Name}
			if identity.Lifetime == core.LifetimeTemporary {
				return identities.Promote(identity.ID, now)
			}
			return nil
		}
		id := core.IdentityID(newOpsUUID())
		result.opsPersonDocument = opsPersonDocument{ID: id, Name: name.DisplayName()}
		result.Created = true
		return identities.Insert(core.Identity{ID: id, Name: name.DisplayName(),
			CanonicalName: name.CanonicalName(), Lifetime: core.LifetimeSaved}, now)
	})
	var fault *Fault
	if errors.As(err, &fault) {
		return opsUserDocument{}, fault
	}
	if err != nil {
		return opsUserDocument{}, unavailable()
	}
	// Native creates or promotes first, then marks only an absent user entry.
	err = store.Write(ctx, func(tx ports.StoreTx) error {
		value := "true"
		_, err := tx.Identities().ApplyMetadata(result.ID, []core.MetadataChange{{
			Key: "user", Expect: core.MetadataExpectation{Mode: core.MetadataAbsent}, Value: &value,
		}})
		return err
	})
	if err != nil {
		return opsUserDocument{}, unavailable()
	}
	return result, nil
}

func selectOpsUserName(tx ports.StoreTx, wanted core.ValidatedName) (*core.Identity, core.ValidatedName, error) {
	beside, err := opsPersonBesideAgent(wanted)
	if err != nil {
		return nil, core.ValidatedName{}, err
	}
	identities := tx.Identities()
	for _, name := range []core.ValidatedName{wanted, beside} {
		identity, err := identities.FindByCanonicalName(name.CanonicalName())
		if err != nil || identity == nil {
			return identity, name, err
		}
		metadata, err := identities.ReadMetadata(identity.ID)
		if err != nil {
			return nil, name, err
		}
		if metadata["user"] == "true" {
			return identity, name, nil
		}
		binding, err := tx.Bindings().FindByIdentity(identity.ID)
		if err != nil || binding == nil {
			return identity, name, err
		}
	}
	return nil, core.ValidatedName{}, &Fault{Code: "USER_NAME_TAKEN",
		Message: "Agents hold both the user name and its -user variant. Set another name with tmt config set user.name <name>."}
}

func (s *requestSession) opsPersonSetting() (string, *Fault) {
	if s.resolveUserName == nil {
		return "", nil
	}
	setting, err := s.resolveUserName()
	if err != nil {
		return "", &Fault{Code: "CONFIG_ERROR", Message: "Could not load delivery settings."}
	}
	return setting, nil
}

func (s *requestSession) respondOpsPerson(ctx context.Context, request Request, now uint64) (any, *Fault) {
	if !emptyObject(request.Input) {
		return nil, invalid()
	}
	setting, fault := s.opsPersonSetting()
	if fault != nil {
		return nil, fault
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if request.Operation == opsUserIdentity {
		login := ""
		if setting == "" {
			login = opsLoginName()
		}
		wanted, fault := opsWantedPerson(setting, login)
		if fault != nil {
			return nil, fault
		}
		return resolveOpsUser(ctx, s.store, wanted, now)
	}
	identity, err := ReadConfiguredPerson(ctx, s.store, setting)
	if err != nil {
		return nil, unavailable()
	}
	var person *opsPersonDocument
	if identity != nil {
		person = &opsPersonDocument{ID: identity.ID, Name: identity.Name}
	}
	return map[string]*opsPersonDocument{"person": person}, nil
}

func newOpsUUID() string {
	var data [16]byte
	rand.Read(data[:])
	data[6] = data[6]&0x0f | 0x40
	data[8] = data[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", data[:4], data[4:6], data[6:8], data[8:10], data[10:])
}
