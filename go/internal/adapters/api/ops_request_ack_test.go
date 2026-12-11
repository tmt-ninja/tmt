package api

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOpsRequestAckSettlesMixedBatchInOrder(t *testing.T) {
	ctx := t.Context()
	s := requestSession{root: storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))}
	if fault := s.open(ctx); fault != nil {
		t.Fatal(fault)
	}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	sender := core.IdentityID("11111111-1111-4111-8111-111111111111")
	recipient := core.IdentityID("22222222-2222-4222-8222-222222222222")
	clock := dispatchWallClock{}
	if err := s.store.Write(ctx, func(tx ports.StoreTx) error {
		for _, id := range []core.IdentityID{sender, recipient} {
			if err := tx.Identities().Insert(core.Identity{ID: id, Name: core.Name(id), CanonicalName: string(id), Lifetime: core.LifetimeSaved}, uint64(clock.NowMs())); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	service := storage.NewRequestService(s.store, clock)
	final := func(operation core.DispatchOperationID) (core.RequestID, uint64) {
		t.Helper()
		accepted, _, err := service.DispatchCreate(ctx, core.DispatchInput{
			OperationID: operation, RecipientIDs: []core.IdentityID{recipient}, Message: "fixture",
			Kind: core.RequestKindRequest, Origin: core.RequestOriginPerson,
			Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender}, Mode: core.RequestDeliveryRequest,
		}, 1)
		if err != nil {
			t.Fatal(err)
		}
		id := accepted.Items[0].RequestID
		incoming, err := service.ShowX(ctx, recipient, core.XIncoming, id)
		if err != nil || incoming.Receipt == nil {
			t.Fatalf("incoming = %+v, %v", incoming, err)
		}
		if _, err := service.SubmitResponse(ctx, core.SubmitResponse{RequestID: id, Receipt: *incoming.Receipt, Body: "final"}); err != nil {
			t.Fatal(err)
		}
		out, err := service.ShowX(ctx, sender, core.XOutgoing, id)
		if err != nil {
			t.Fatal(err)
		}
		return id, out.Exchange.Revision
	}
	stale, current := final("33333333-3333-4333-8333-333333333333")
	exact, revision := final("44444444-4444-4444-8444-444444444444")
	const missing = "req_55555555-5555-4555-8555-555555555555"
	call := func(caller, items string) SessionResponse {
		t.Helper()
		response, err := s.respond([]byte(fmt.Sprintf(`{"version":1,"operation":"requests.ack","identity":%q,"input":{"items":[%s]}}`, caller, items)))
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	one := fmt.Sprintf(`{"requestId":%q,"revision":%d}`, exact, revision)
	duplicate := call(string(sender), one+","+one)
	var fault struct{ Error struct{ Code string } }
	if duplicate.Status != 1 || json.Unmarshal(duplicate.Body, &fault) != nil || fault.Error.Code != "API_INPUT_INVALID" {
		t.Fatalf("duplicate = %+v", duplicate)
	}
	batch := fmt.Sprintf(`{"requestId":%q,"revision":%d},{"requestId":%q,"revision":1},%s`, stale, current-1, missing, one)
	response := call(string(sender), batch)
	var document struct {
		Items []struct {
			RequestID core.RequestID `json:"requestId"`
			Revision  uint64         `json:"revision"`
			Status    string         `json:"status"`
			Current   *uint64        `json:"current"`
		}
	}
	if response.Status != 0 || json.Unmarshal(response.Body, &document) != nil || len(document.Items) != 3 {
		t.Fatalf("batch = %s (status %d)", response.Body, response.Status)
	}
	if a, b, c := document.Items[0], document.Items[1], document.Items[2]; a.RequestID != stale || a.Status != "conflict" ||
		a.Revision != current-1 || a.Current == nil || *a.Current != current || b.RequestID != missing || b.Status != "notFound" ||
		c.RequestID != exact || c.Revision != revision || c.Status != "acknowledged" || c.Current != nil {
		t.Fatalf("batch = %s", response.Body)
	}
	response = call(string(sender), one)
	if response.Status != 0 || json.Unmarshal(response.Body, &document) != nil || len(document.Items) != 1 || document.Items[0].Status != "already" {
		t.Fatalf("replay = %s", response.Body)
	}
	active, err := service.ListX(ctx, core.XQuery{Identity: sender, Direction: core.XOutgoing})
	if err != nil || len(active.Items) != 1 || active.Items[0].RequestID != stale {
		t.Fatalf("unacknowledged = %+v, %v", active, err)
	}
}
