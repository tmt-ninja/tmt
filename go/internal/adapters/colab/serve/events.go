package serve

import (
	"context"
	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"net/http"
	"strings"
	"time"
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
		s.writer.Lock()
		changed, err := s.owner.RevokeRemote(ctx, e.ID, e.Grant, uint64(time.Now().UnixMilli()))
		s.writer.Unlock()
		if err != nil {
			deny(w, 503)
			return
		}
		if changed {
			s.nudgeRekey()
			var sockets []*websocket.Conn
			s.hub.Lock()
			for peer := range s.peers {
				if peer.device.ID == e.ID {
					sockets = append(sockets, peer.conn)
				}
			}
			s.hub.Unlock()
			for _, socket := range sockets {
				_ = socket.CloseNow()
			}
		}
	default:
		deny(w, 400)
		return
	}
	reply(w, 200, "text/plain", []byte("OK"))
}
