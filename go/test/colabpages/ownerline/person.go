package ownerline

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// byPerson does what a tool would, in a tab of the person who signs in.
func byPerson(t *testing.T, w shares.Workspace, p shares.Page, tool string, arguments object) (ok bool, said string) {
	t.Helper()
	path := "/api/guest/" + p.Remote
	if tool == "read_page" {
		code, raw := Ask(t, w, "GET", path, "", nil)
		return code == 200, fmt.Sprintf("%d %s", code, raw)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(w.Address, "http")+path, &websocket.DialOptions{Subprotocols: []string{"colab-guest-v1"}})
	if err != nil {
		return false, err.Error()
	}
	defer socket.CloseNow()
	socket.SetReadLimit(1 << 20)
	send := func(frame object) error {
		raw, err := json.Marshal(frame)
		must(t, err)
		return socket.Write(ctx, websocket.MessageText, raw)
	}
	// until reads whole messages, which come in pieces, up to one of these types.
	until := func(types ...string) (string, []byte, error) {
		var whole []byte
		for {
			_, raw, err := socket.Read(ctx)
			if err != nil {
				return "", nil, err
			}
			var piece struct {
				Type, Bytes  string
				Index, Count int
			}
			must(t, json.Unmarshal(raw, &piece))
			data, err := base64.RawURLEncoding.DecodeString(piece.Bytes)
			must(t, err)
			if whole = append(whole, data...); piece.Index+1 < piece.Count {
				continue
			}
			for _, want := range types {
				if piece.Type == want {
					return want, whole, nil
				}
			}
			whole = nil
		}
	}
	if err = send(object{"type": "page-join", "writer": colabmodel.NewGeneratedID(), "fresh": true}); err != nil {
		return false, err.Error()
	}
	_, raw, err := until("page-joined")
	if err != nil {
		return false, err.Error()
	}
	var joined struct{ Revision uint64 }
	must(t, json.Unmarshal(raw, &joined))
	switch tool {
	case "edit_blocks":
		ops := []object{}
		for _, one := range arguments["ops"].([]any) {
			op := maps.Clone(one.(object))
			if op["id"] == nil {
				op["id"] = colabmodel.NewGeneratedID()
			}
			ops = append(ops, op)
		}
		err = send(object{"type": "page-change", "change": object{"number": 1, "base": joined.Revision, "ops": []object{{"edit": object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}}}})
	case "comment":
		err = send(object{"type": "comment", "operation": colabmodel.NewGeneratedID(), "comment": arguments})
	default:
		t.Fatal("a person has no", tool)
	}
	if err != nil {
		return false, err.Error()
	}
	kind, raw, err := until("page-changed", "page-refused", "commented")
	if err != nil {
		return false, err.Error()
	}
	var answer struct{ Code string }
	must(t, json.Unmarshal(raw, &answer))
	return kind != "page-refused" && answer.Code == "", string(raw)
}
