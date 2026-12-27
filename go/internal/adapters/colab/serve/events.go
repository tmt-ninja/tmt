package serve

import (
	"context"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"log"
	"net/http"
	"strings"
	"unicode"
)

func (s *Server) deviceEvent(ctx context.Context, w http.ResponseWriter, body []byte) {
	var e struct {
		Kind  string  `json:"type"`
		ID    string  `json:"deviceId"`
		Grant uint64  `json:"grantRevision"`
		Name  *string `json:"name"`
	}
	if strict(body, &e) != nil || !colabmodel.ValidGeneratedID(e.ID) || e.Grant == 0 || e.Grant > 9007199254740991 {
		deny(w, 400)
		return
	}
	switch e.Kind {
	case "device.renamed":
		if e.Name == nil || strings.TrimSpace(*e.Name) == "" || len(*e.Name) > 64 || strings.IndexFunc(*e.Name, unicode.IsControl) >= 0 {
			deny(w, 400)
			return
		}
	case "device.revoked":
		if e.Name != nil {
			deny(w, 400)
			return
		}
		// It waits for no writer: the store's own transaction is enough.
		changed, err := s.owner.RevokeRemote(ctx, e.ID, e.Grant)
		if err != nil {
			deny(w, 503)
			return
		}
		if changed {
			ctx := context.WithoutCancel(ctx)
			s.hub.Lock()
			s.refreshPeers(ctx, e.ID, "")
			if s.owner.Pages != nil {
				s.owner.Pages.Remove(ctx, e.ID)
			}
			if set := s.openedBoards(); set != nil {
				if err := set.Remove(ctx, e.ID); err != nil {
					log.Printf("colab: whiteboards: a removed device: %v", err)
				}
			}
			s.hub.Unlock()
			s.nudgeEnded()
		}
	default:
		deny(w, 400)
		return
	}
	reply(w, 200, "text/plain", []byte("OK"))
}
