package core

type Lifetime string

const (
	LifetimeTemporary Lifetime = "temporary"
	LifetimeSaved     Lifetime = "saved"
)

// Identity represents an active durable identity. Storage preserves its
// historical canonical key and timestamps when reading it.
type Identity struct {
	ID            IdentityID
	Name          Name
	CanonicalName string
	Lifetime      Lifetime
	CreatedAt     string
	UpdatedAt     string
	AutoNamed     bool
}

// IdentityReader reads active identities without inferring their presence.
type IdentityReader interface {
	FindByID(IdentityID) (*Identity, error)
	FindByCanonicalName(string) (*Identity, error)
}

// IsCanonicalIdentityID recognizes lowercase RFC 4122 version 4 UUIDs.
func IsCanonicalIdentityID(value string) bool {
	if len(value) != 36 || value[14] != '4' ||
		(value[19] != '8' && value[19] != '9' && value[19] != 'a' && value[19] != 'b') {
		return false
	}
	for i := range len(value) {
		c := value[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return false
			}
		}
	}
	return true
}

// ResolveIdentity is native storage identities.rs resolve_identity, the
// explicit CLI/API selection (stop, run, resume, --identity, api): an active
// UUID, else the identity whose key is the selector's normalized name. It
// validates nothing, so target-shaped text that names no identity is simply
// not found. HostTargets.ResolveIdentity is the validating lookup (native
// identity::find_by_name) for name and target selection.
func ResolveIdentity(records IdentityReader, selector string) (*Identity, error) {
	if IsCanonicalIdentityID(selector) {
		identity, err := records.FindByID(IdentityID(selector))
		if err != nil || identity != nil {
			return identity, err
		}
	}
	return records.FindByCanonicalName(NormalizeName(selector))
}

// ResolveIdentity prefers the active UUID, then uses this invocation's naming rules.
func (targets HostTargets) ResolveIdentity(records IdentityReader, selector string) (*Identity, error) {
	if IsCanonicalIdentityID(selector) {
		identity, err := records.FindByID(IdentityID(selector))
		if err != nil || identity != nil {
			return identity, err
		}
	}
	return targets.FindIdentityByName(records, selector)
}

func FindIdentityByName(records IdentityReader, name string) (*Identity, error) {
	return RegisteredHostTargets().FindIdentityByName(records, name)
}

func (targets HostTargets) FindIdentityByName(records IdentityReader, name string) (*Identity, error) {
	validated, refusal := targets.ValidateName(name)
	if refusal == nil {
		return records.FindByCanonicalName(validated.CanonicalName())
	}
	legacy, err := ValidateExistingName(name)
	if err != nil {
		return nil, err
	}
	identity, err := records.FindByCanonicalName(legacy.CanonicalName())
	if err != nil || identity != nil {
		return identity, err
	}
	return nil, refusal
}

// AddressesPane lets an existing identity keep a name subsequently reserved
// by a host. tmux targets have always been reserved.
func AddressesPane(records IdentityReader, selector string) (bool, error) {
	return RegisteredHostTargets().AddressesPane(records, selector)
}

// AddressesPane preserves existing names even after a host reserves their syntax.
func (targets HostTargets) AddressesPane(records IdentityReader, selector string) (bool, error) {
	if !targets.IsPaneTarget(selector) {
		return false, nil
	}
	name, err := ValidateExistingName(selector)
	if err != nil {
		return true, nil
	}
	identity, err := records.FindByCanonicalName(name.CanonicalName())
	return err == nil && identity == nil, err
}
