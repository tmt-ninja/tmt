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
		switch r.Operation {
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
