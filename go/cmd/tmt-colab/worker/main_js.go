// Command worker runs one synchronous page operation per call from workerd.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"runtime/debug"
	"syscall/js"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/objectstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

type object = map[string]any

func main() {
	debug.SetMemoryLimit(32 << 20)
	debug.SetGCPercent(40)
	js.Global().Set("colabTurn", js.FuncOf(dispatch))
	select {}
}

// A turn and its store live only for the call. Even reopening the same
// socket constructs a new service from the object's own data.
type turn struct {
	context.Context
	bridge, in js.Value
	id         string
	store      *objectstore.Store
	service    *sharepage.Service
	address    colabpage.Address
	out        object
}

func dispatch(_ js.Value, args []js.Value) (reply any) {
	defer func() {
		if recover() != nil {
			reply = fail(503, "UNAVAILABLE")
		}
	}()
	t := &turn{Context: context.Background(), bridge: args[0], id: args[1].String(), in: args[3], out: object{"status": 204}}
	if !colabmodel.ValidGeneratedID(t.id) {
		return fail(404, "NOT_FOUND")
	}
	op := args[2].String()
	db := objectstore.SQLite{Bridge: t.bridge}
	t.store = objectstore.New(db, t.id)
	t.service = sharepage.New(t.store, nil, t)
	defer func() { t.service.Close() }()
	var err error
	switch op {
	case "seal", "open":
		err = t.piece(op)
	case "check", "mcpCheck", "socket", "upload", "download", "mcp":
		kind := colabpage.BrowserAddress
		if op == "mcp" || op == "mcpCheck" {
			kind = colabpage.MCPAddress
		}
		if op == "socket" {
			t.address, err = t.service.StillOpen(t, t.text("address"))
		} else {
			t.address, err = t.service.Address(t, t.id, t.text("secret"), kind)
		}
		if err != nil || t.address.Kind != kind || t.address.Page != t.id {
			if op == "mcp" || op == "mcpCheck" {
				return fail(404, "SHARE_ENDED")
			}
			return fail(401, "SHARE_ENDED")
		}
		t.service.Close()
		t.store, err = objectstore.ForGuest(db, t.id, t.address.ID, kind)
		if err != nil {
			return failure(err)
		}
		t.service = sharepage.New(t.store, nil, t)
		t.out["address"] = t.address.ID
		t.out["edit"] = t.address.Edit
		err = t.guest(op)
	default:
		err = t.owner(op)
	}
	if err != nil {
		return failure(err)
	}
	return t.out
}

func (t *turn) text(key string) string { return t.in.Get(key).String() }
func (t *turn) Commented(string)       { t.out["commented"] = true }
func (t *turn) DiskRefuses(error) bool { return false }
func (t *turn) Report(error)           {}

func encode(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func (t *turn) answer(value any) { t.out["status"] = 200; t.out["body"] = encode(value) }
func fail(status int, code string) object {
	return object{"status": status, "body": encode(object{"code": code})}
}

func failure(err error) object {
	switch {
	case errors.Is(err, sharepage.ErrInvalid), errors.Is(err, colabmodel.ErrInvalid):
		return fail(400, "INVALID")
	case errors.Is(err, sharepage.ErrUnknown), errors.Is(err, sharepage.ErrNoFile):
		return fail(404, "NOT_FOUND")
	case errors.Is(err, colabpage.ErrFrozen):
		return fail(409, "SHARE_FROZEN")
	case errors.Is(err, sharepage.ErrOpen):
		return fail(409, "SHARE_OPEN")
	case errors.Is(err, sharepage.ErrFiles):
		return fail(409, "FILES_FULL")
	case errors.Is(err, sharepage.ErrTaken), errors.Is(err, colabpage.ErrPageTaken), errors.Is(err, colabpage.ErrAddressTaken):
		return fail(409, "SHARE_EXISTS")
	case errors.Is(err, objectstore.ErrCapacity):
		return fail(413, "CAPACITY")
	case errors.Is(err, pageops.ErrEnded), errors.Is(err, colabpage.ErrDenied):
		return fail(401, "SHARE_ENDED")
	case errors.Is(err, pageops.ErrViewOnly):
		return fail(403, "SHARE_VIEW_ONLY")
	}
	return fail(503, "UNAVAILABLE")
}
