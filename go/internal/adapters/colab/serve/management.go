package serve

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// BrowserManagementPath takes management requests a paired owner browser
// signs with its registered device key.
const BrowserManagementPath = "/api/management"

var errExpired = errors.New("EXPIRED")

// browserManage verifies the sender, signature and validity window, then
// applies the operation through the same owner path as a local request.
func (s *Server) browserManage(ctx context.Context, w http.ResponseWriter, device colabstore.DeviceContext, body []byte) {
	out, err := func() (any, error) {
		var env struct {
			Request   string `json:"request"`
			Payload   string `json:"payload"`
			Signature string `json:"signature"`
		}
		if strict(body, &env) != nil {
			return nil, colabstore.ErrInvalid
		}
		request, okRequest := colabmodel.Binary(env.Request, 1024)
		payload, okPayload := colabmodel.Binary(env.Payload, 16<<10)
		signature, okSignature := colabmodel.Binary(env.Signature, 64)
		if !okRequest || !okPayload || !okSignature || len(signature) != 64 {
			return nil, colabstore.ErrInvalid
		}
		r, err := colabmodel.DecodeManagement(request, payload)
		if err != nil {
			return nil, colabstore.ErrInvalid
		}
		if r.Space != s.Space() || r.SenderDevice != device.ID {
			return nil, colabstore.ErrDenied
		}
		signer, err := s.owner.Store.ManagementSigner(ctx, s.owner.Key, device)
		if err != nil {
			return nil, colabstore.ErrDenied
		}
		if !colabmodel.VerifySignature(signer[:], request, signature) {
			return nil, colabstore.ErrDenied
		}
		if now := uint64(time.Now().UnixMilli()); now < r.IssuedAt || now >= r.ExpiresAt {
			return nil, errExpired
		}
		// Display-only requests name no revision and change only the owner's list.
		switch r.Operation {
		case "page.projects", "page.pin":
			if r.ExpectedRevision != "" {
				return nil, colabstore.ErrInvalid
			}
			if err := s.displayOnly(ctx, r.Operation, r.Page, payload); err != nil {
				return nil, err
			}
			head, err := s.membershipHead(ctx, r.Page)
			if err != nil {
				return nil, err
			}
			return object{"operationId": r.OperationID, "membershipHead": head}, nil
		case "page.share", "page.history", "page.archive", "page.unarchive", "page.delete", "retention.set", "epoch.advance", "link.add", "link.remove":
		default:
			return nil, colabstore.ErrInvalid
		}
		m, err := json.Marshal(Management{Space: r.Space, Page: r.Page, Revision: r.ExpectedRevision, ID: r.OperationID, Operation: r.Operation, Payload: base64.RawURLEncoding.EncodeToString(payload)})
		if err != nil {
			return nil, err
		}
		value, err := s.manage(ctx, m)
		if err != nil {
			return nil, err
		}
		ack, err := managementAck(r.OperationID, value)
		if err == nil && r.Operation == "page.delete" {
			ack["storage"] = "pending"
		}
		return ack, err
	}()
	if err == nil {
		respond(w, 200, out)
		return
	}
	status, code := 503, "UNAVAILABLE"
	switch {
	case errors.Is(err, errExpired):
		status, code = 403, "EXPIRED"
	case errors.Is(err, colabstore.ErrDenied):
		status, code = 403, "DENIED"
	case errors.Is(err, colabstore.ErrConflict):
		status, code = 409, "STALE_HEAD"
	case errors.Is(err, colabstore.ErrCapacity):
		status, code = 503, "CAPACITY"
	case errors.Is(err, colabstore.ErrInvalid), errors.Is(err, colabmodel.ErrInvalid):
		status, code = 400, "INVALID"
	}
	respond(w, status, object{"code": code})
}

// managementAck reduces any owner outcome to the public acknowledgment: the
// operation and the membership head its last statement made.
func managementAck(operation string, value any) (object, error) {
	if ack, ok := value.(object); ok && ack["membershipHead"] != nil {
		return object{"operationId": operation, "membershipHead": ack["membershipHead"]}, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var receipt struct{ Statements []json.RawMessage }
	if json.Unmarshal(raw, &receipt) != nil || len(receipt.Statements) == 0 {
		return nil, colabstore.ErrInvalid
	}
	last := receipt.Statements[len(receipt.Statements)-1]
	return transitionAck(operation, []byte(`{"statements":[`+string(last)+`]}`))
}

func (s *Server) displayOnly(ctx context.Context, operation, page string, payload []byte) error {
	if operation == "page.pin" {
		var pin struct {
			Page   string `json:"pageId"`
			Pinned bool   `json:"pinned"`
		}
		if strict(payload, &pin) != nil || pin.Page != page || !colabmodel.ValidGeneratedID(page) {
			return colabstore.ErrInvalid
		}
		return s.owner.Store.SetPinned(ctx, page, pin.Pinned)
	}
	var change struct {
		Pages []colabstore.ProjectChange `json:"pages"`
	}
	if strict(payload, &change) != nil || len(change.Pages) == 0 || change.Pages[0].Page != page {
		return colabstore.ErrInvalid
	}
	for _, c := range change.Pages {
		if !colabmodel.ValidGeneratedID(c.Page) || c.Projects == nil {
			return colabstore.ErrInvalid
		}
	}
	return s.owner.Store.SetProjects(ctx, change.Pages)
}

// membershipHead is the owner's current membership head, read through the
// page a display-only request names, as its acknowledgment names it.
func (s *Server) membershipHead(ctx context.Context, page string) (object, error) {
	snap, err := s.owner.Store.Snapshot(ctx, s.owner.Key, page)
	if err != nil {
		return nil, err
	}
	head := snap.Authority.Head
	return object{"revision": number(head.Revision), "statementHash": encode(head.Hash[:])}, nil
}
