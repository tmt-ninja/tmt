package storage

import (
	"encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// detachedAgentsKey holds the processes that ran the member's sessions when
// their bindings were removed, by session.
const detachedAgentsKey = "resume.detached"

// detachedAgent has the short names of one entry, so that a session for every
// driver fits in one metadata value.
type detachedAgent struct {
	PID   uint64 `json:"pid"`
	Start string `json:"start"`
}

func (r bindingRows) detachedAgents(id core.IdentityID) (map[string]detachedAgent, error) {
	metadata, err := r.Identities().ReadMetadata(id)
	if err != nil {
		return nil, err
	}
	var agents map[string]detachedAgent
	if json.Unmarshal([]byte(metadata[detachedAgentsKey]), &agents) != nil || agents == nil {
		return map[string]detachedAgent{}, nil
	}
	return agents, nil
}

// keepDetachedAgent remembers which process ran the session of a binding that
// is about to go (#8964). Of the others, only the sessions that the member can
// still resume stay, so there is at most one for each driver.
func (r bindingRows) keepDetachedAgent(binding core.Binding) error {
	agent, session := binding.Session.Runtime, binding.Session.ProviderSessionID
	if agent == nil || session == nil {
		return nil
	}
	agents, err := r.detachedAgents(binding.IdentityID)
	if err != nil {
		return err
	}
	for other := range agents {
		var remembered bool
		if err := r.one(`SELECT EXISTS(SELECT 1 FROM identity_session_preferences WHERE identity_id=?1 AND provider_session_id=?2)
			OR EXISTS(SELECT 1 FROM identity_resume_records WHERE identity_id=?1 AND provider_session_id=?2)`,
			binding.IdentityID, other).Scan(&remembered); err != nil {
			return err
		}
		if !remembered {
			delete(agents, other)
		}
	}
	agents[*session] = detachedAgent{agent.PID, agent.StartIdentity}
	encoded, err := json.Marshal(agents, json.Deterministic(true))
	if err != nil {
		return err
	}
	// Like a launch preset, it is left out when the user's own entries fill the
	// member's metadata: a pane can always be given up.
	document := string(encoded)
	_, err = r.applyLaunchPreset(binding.IdentityID, []core.MetadataChange{{Key: detachedAgentsKey, Value: &document}})
	return err
}

// FindDetachedAgent answers the process that ran this session when the member
// last lost a binding with it. Whether it still runs is for the caller to read.
func (r bindingRows) FindDetachedAgent(id core.IdentityID, session string) (*core.ProcessIncarnation, error) {
	agents, err := r.detachedAgents(id)
	agent, found := agents[session]
	if err != nil || !found {
		return nil, err
	}
	return &core.ProcessIncarnation{PID: agent.PID, StartIdentity: agent.Start}, nil
}
