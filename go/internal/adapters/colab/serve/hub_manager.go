package serve

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A hub in a container has no browser of its own machine. There, a browser that
// the owner gave the manage right makes and archives pages and invites the
// guest. Any other confirmed browser works on pages only, as on any space.
func (s *Server) hubManager(d colabstore.DeviceContext) bool {
	return d.HubManager() && s.isHub()
}

// hubManagerRoute names what that browser reaches beyond
// remoteOwnerRoute.
func hubManagerRoute(method, name string) bool {
	return method == http.MethodPost && name == BrowserManagementPath || method == http.MethodGet && name == "/api/templates"
}

// hubManagerOperation is a closed list. A deleted page does not come back, so
// deleting stays at the terminal, with links, retention, templates, storage and
// everything about agents.
func hubManagerOperation(operation string, payload []byte) bool {
	switch operation {
	case "page.archive", "page.unarchive", "guest.read", "guest.invite", "guest.remove":
		return true
	case "page.new":
		var named struct {
			Owner   json.RawMessage `json:"owner"`
			Creator json.RawMessage `json:"creator"`
		}
		return json.Unmarshal(payload, &named) == nil && named.Owner == nil && named.Creator == nil
	}
	return false
}

// managementSigner is the key that signs this device's requests, if it may
// make this one at all.
func (s *Server) managementSigner(ctx context.Context, d colabstore.DeviceContext, r colabmodel.ManagementRequest, payload []byte) ([32]byte, error) {
	if !d.RemoteOwner() {
		return s.owner.Store.ManagementSigner(ctx, s.owner.Key, d)
	}
	if !s.hubManager(d) || !hubManagerOperation(r.Operation, payload) {
		return [32]byte{}, colabstore.ErrDenied
	}
	return s.owner.Store.HubManagerSigner(ctx, s.owner.Key, d)
}
