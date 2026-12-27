package driverprotocol

import (
	"encoding/json"
	"errors"
)

const (
	StatusSessionsMax = 256
	statusVersionMax  = 64
)

// HostStatusRequest asks for the state of the host program; without a socket, for
// the server that the caller would use.
type HostStatusRequest struct {
	Socket *string `json:"socket"`
}

func (r *HostStatusRequest) UnmarshalJSON(data []byte) error {
	if err := requireFields(data, []string{"socket"}, nil); err != nil {
		return err
	}
	type alias HostStatusRequest
	return json.Unmarshal(data, (*alias)(r))
}

// HostStatusResponse answers host-status. A host that is not installed is an answer.
type HostStatusResponse struct {
	Installed bool                `json:"installed"`
	Running   bool                `json:"running"`
	Version   *string             `json:"version"`
	Sessions  []HostStatusSession `json:"sessions"`
	Truncated bool                `json:"truncated"`
	Keys      *struct{}           `json:"keys"`
}

func (r *HostStatusResponse) UnmarshalJSON(data []byte) error {
	if err := requireFields(data, []string{"version", "keys"}, []string{"installed", "running", "sessions", "truncated"}); err != nil {
		return err
	}
	type alias HostStatusResponse
	return json.Unmarshal(data, (*alias)(r))
}

// HostStatusSession is one session, in the order a person sees them.
type HostStatusSession struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (s *HostStatusSession) UnmarshalJSON(data []byte) error {
	if err := requireFields(data, nil, []string{"id", "name"}); err != nil {
		return err
	}
	type alias HostStatusSession
	return json.Unmarshal(data, (*alias)(s))
}

func (HostStatusResponse) Op() Op { return OpHostStatus }

func (r HostStatusResponse) Check(_ *Grammar) error {
	if r.Keys != nil || r.Truncated && len(r.Sessions) == 0 {
		return errors.New("unexpected key settings or empty truncated session list")
	}
	if r.Running && !r.Installed || !r.Running && len(r.Sessions) != 0 {
		return errors.New("only an installed host runs, and only a running one has sessions")
	}
	if r.Version != nil && (*r.Version == "" || !plain(*r.Version, statusVersionMax)) {
		return errors.New("the version must be 1-64 bytes of text")
	}
	if len(r.Sessions) > StatusSessionsMax {
		return errors.New("more than 256 sessions")
	}
	seen := make(map[string]bool, len(r.Sessions))
	for _, session := range r.Sessions {
		if !layoutID(session.ID) || seen[session.ID] || !plain(session.Name, nameMax) {
			return errors.New("a session is malformed or listed twice")
		}
		seen[session.ID] = true
	}
	return nil
}
