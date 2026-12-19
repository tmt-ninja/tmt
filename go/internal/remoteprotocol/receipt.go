package remoteprotocol

import (
	"encoding/base64"
	"encoding/json/v2"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/output"
)

var supportedScopes = [...]string{"agents.read", "check.read", "results.read", "status.read", "talk"}

// Grant is the durable policy from which Remote builds an authenticated receipt.
// Agents preserves the database representation: "all" or a JSON array.
type Grant struct {
	ClientID    string
	PublicKey   [32]byte
	Kind        string
	Origin      string
	Name        string
	Agents      string
	Scopes      []string
	Mode        string
	IssuedAtMs  uint64
	ExpiresAtMs *uint64
	Revision    uint64
	Disabled    bool
}

// Authority contains the interpreted allowlist and mode of a validated grant.
type Authority struct {
	all    bool
	agents []string
	hold   bool
}

func (grant Grant) Authority() (Authority, error) {
	if NetworkOrigin(grant.Origin) {
		if grant.Agents != "[]" || !slices.Equal(grant.Scopes, []string{"ext.use"}) || grant.Mode != "direct" || grant.ExpiresAtMs == nil || grant.Kind != "browser" && grant.Kind != "cli" {
			return Authority{}, errInvalidBytes
		}
	}
	authority := Authority{all: grant.Agents == "all", hold: grant.Mode == "hold"}
	if (grant.Mode != "direct" && grant.Mode != "hold") || grant.Revision == 0 || grant.Revision > maxTimestamp ||
		grant.IssuedAtMs > maxTimestamp || (grant.ExpiresAtMs != nil && *grant.ExpiresAtMs > maxTimestamp) {
		return Authority{}, errInvalidBytes
	}
	if !authority.all {
		if err := json.Unmarshal([]byte(grant.Agents), &authority.agents); err != nil ||
			authority.agents == nil || len(authority.agents) > 256 {
			return Authority{}, errInvalidBytes
		}
		for i, id := range authority.agents {
			if !canonicalID(id) || (i > 0 && authority.agents[i-1] >= id) {
				return Authority{}, errInvalidBytes
			}
		}
	}
	for i, scope := range grant.Scopes {
		if !(scope == "ext.use" && NetworkOrigin(grant.Origin)) && !slices.Contains(supportedScopes[:], scope) || (i > 0 && grant.Scopes[i-1] >= scope) {
			return Authority{}, errInvalidBytes
		}
	}
	return authority, nil
}

func (authority Authority) PermitsAgent(id string) bool {
	if !canonicalID(id) {
		return false
	}
	_, selected := slices.BinarySearch(authority.agents, id)
	return authority.all || selected
}

func (authority Authority) HoldsDispatch() bool { return authority.hold }

func (grant Grant) LiveAt(nowMs uint64) bool {
	if grant.Disabled || (grant.ExpiresAtMs != nil && nowMs >= *grant.ExpiresAtMs) {
		return false
	}
	_, err := grant.Authority()
	return err == nil
}

type receiptGrant struct {
	ClientID    string   `json:"clientId"`
	MachineID   string   `json:"machineId"`
	Profile     string   `json:"profile"`
	PublicKey   string   `json:"publicKey"`
	Kind        string   `json:"kind"`
	Origin      string   `json:"origin"`
	Name        string   `json:"name"`
	Agents      any      `json:"agents"`
	Scopes      []string `json:"scopes"`
	Mode        string   `json:"mode"`
	IssuedAtMs  uint64   `json:"issuedAtMs"`
	ExpiresAtMs *uint64  `json:"expiresAtMs"`
	Revision    uint64   `json:"revision"`
	Disabled    bool     `json:"disabled"`
}

// ReceiptBytes serializes the native receipt shape in its wire member order.
// It does not issue or persist the grant.
func ReceiptBytes(grant Grant, machineID string, machineKey [32]byte) ([]byte, error) {
	authority, err := grant.Authority()
	if err != nil {
		return nil, err
	}
	var agents any = authority.agents
	if authority.all {
		agents = "all"
	}
	encoded := base64.RawURLEncoding.EncodeToString
	return output.Marshal(struct {
		Grant            receiptGrant `json:"grant"`
		MachinePublicKey string       `json:"machinePublicKey"`
	}{
		receiptGrant{grant.ClientID, machineID, profile, encoded(grant.PublicKey[:]), grant.Kind, grant.Origin, grant.Name,
			agents, append([]string{}, grant.Scopes...), grant.Mode, grant.IssuedAtMs, grant.ExpiresAtMs, grant.Revision, grant.Disabled},
		encoded(machineKey[:]),
	})
}
