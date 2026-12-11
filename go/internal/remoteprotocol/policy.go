package remoteprotocol

import (
	"encoding/json"
	"errors"
	"slices"
)

const OwnerPolicyVersion = 2

var ErrOwnerPolicy = errors.New("Invalid owner pairing policy: use a bounded device name and expiry; --agents and --hold require --talk and distinct canonical UUIDs.")

var ErrExpiredOwnerPolicy = errors.New("The selected grant expiry has passed; pair again.")

// OwnerPolicy is supplied by the owner control path. Enrollment can never
// select sending, an allowlist, a hold, an expiry or a final name.
type OwnerPolicy struct {
	Talk        bool     `json:"talk"`
	Agents      []string `json:"agents"`
	Hold        bool     `json:"hold"`
	Name        *string  `json:"name,omitempty"`
	ExpiresAtMs *uint64  `json:"expiresAtMs,omitempty"`
}

func (policy OwnerPolicy) Validate() error {
	if (policy.Name != nil && !ValidDeviceName(*policy.Name)) ||
		(policy.ExpiresAtMs != nil && (*policy.ExpiresAtMs == 0 || *policy.ExpiresAtMs > maxTimestamp)) ||
		(!policy.Talk && (policy.Agents != nil || policy.Hold)) ||
		(policy.Agents != nil && (len(policy.Agents) == 0 || len(policy.Agents) > 256)) {
		return ErrOwnerPolicy
	}
	for i, agent := range policy.Agents {
		if !canonicalID(agent) || (i > 0 && policy.Agents[i-1] >= agent) {
			return ErrOwnerPolicy
		}
	}
	return nil
}

// GrantFor projects an already proved and owner-confirmed enrollment into
// the initial native grant. The issuer must recheck expiry in its transaction.
func (policy OwnerPolicy) GrantFor(enrollment Enrollment, clientID string, issuedAt uint64) (Grant, error) {
	if err := policy.Validate(); err != nil {
		return Grant{}, err
	}
	if !remoteID(clientID) || issuedAt > maxTimestamp {
		return Grant{}, errInvalidBytes
	}
	if _, err := enrollment.CanonicalBytes(); err != nil {
		return Grant{}, err
	}
	var expires *uint64
	if policy.ExpiresAtMs != nil {
		if *policy.ExpiresAtMs <= issuedAt {
			return Grant{}, ErrExpiredOwnerPolicy
		}
		value := *policy.ExpiresAtMs
		expires = &value
	}
	name := enrollment.Name
	if policy.Name != nil {
		name = *policy.Name
	}
	agents := "all"
	if policy.Agents != nil {
		// Validate admits only canonical UUID strings and bounds this list.
		selected, err := json.Marshal(policy.Agents)
		if err != nil {
			return Grant{}, err
		}
		agents = string(selected)
	}
	mode := "direct"
	if policy.Hold {
		mode = "hold"
	}
	scopes := slices.Clone(supportedScopes[:len(supportedScopes)-1])
	if policy.Talk {
		scopes = append(scopes, "talk")
	}
	return Grant{ClientID: clientID, PublicKey: enrollment.PublicKey, Kind: enrollment.Kind, Origin: enrollment.Origin,
		Name: name, Agents: agents, Scopes: scopes, Mode: mode, IssuedAtMs: issuedAt, ExpiresAtMs: expires, Revision: 1}, nil
}
