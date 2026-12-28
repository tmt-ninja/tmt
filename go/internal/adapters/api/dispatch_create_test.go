package api

import (
	"context"
	"encoding/json/jsontext"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Mirrors the native dispatch decoder's strict field and audience distinctions.
func TestDispatchCreateDecode(t *testing.T) {
	const first = "11111111-1111-4111-8111-111111111111"
	const second = "22222222-2222-4222-8222-222222222222"
	const base = `{"operationId":"33333333-3333-4333-8333-333333333333","message":"ok","recipientIds":`
	query := func(recipients, extra string) (core.DispatchInput, bool) {
		return decodeDispatchCreate(jsontext.Value(base + recipients + extra + "}"))
	}
	input, ok := query(`["`+second+`","`+first+`","`+second+`"]`, "")
	if !ok || !slices.Equal(input.RecipientIDs, []core.IdentityID{first, second}) ||
		input.Origin != core.RequestOriginPerson || input.Kind != core.RequestKindRequest ||
		input.Mode != core.RequestDeliveryRequest || input.KeepReply {
		t.Fatalf("normalization: %+v, %t", input, ok)
	}
	if got, ok := query(`["`+first+`"]`, `,"remoteDevice":"Phone"`); !ok || got.RemoteDevice != "Phone" || got.Message != "ok" {
		t.Fatalf("remote dispatch: %+v, %t", got, ok)
	}
	for _, extra := range []string{
		`,"remoteDevice":null`, `,"remoteDevice":""`, `,"remoteDevice":"a\nb"`, `,"remoteDevice":"Phone","origin":"automation"`,
		`,"keepReply":null`, `,"kind":null`, `,"mode":null`, `,"origin":"person"`,
		`,"room":{"kind":"direct","roomId":"` + first + `","revision":null}`,
		`,"room":{"kind":"roster","roomId":"` + first + `","revision":0}`,
		`,"mode":"passthrough","kind":"announcement"`,
		`,"parentRequestId":"req_00000000-0000-0000-0000-000000000000"`,
	} {
		if _, ok := query(`["`+first+`"]`, extra); ok {
			t.Errorf("accepted invalid field combination %s", extra)
		}
	}
}

func TestRemoteDeviceRequiresServingDoor(t *testing.T) {
	const input = `{"operationId":"33333333-3333-4333-8333-333333333333","recipientIds":["11111111-1111-4111-8111-111111111111"],"message":"hello","remoteDevice":"Phone"}`
	for _, identity := range []*string{nil, new("22222222-2222-4222-8222-222222222222")} {
		var session requestSession
		_, fault := session.createDispatch(t.Context(), Request{Operation: dispatchCreate, Input: jsontext.Value(input), Anonymous: identity == nil, Identity: identity})
		if fault == nil || fault.Code != "API_INPUT_INVALID" {
			t.Fatalf("unexpected refusal: %+v", fault)
		}
	}
}

func TestDoorDispatchBindsOriginatorAndInput(t *testing.T) {
	frozen := []byte(`{"version":1,"operation":"dispatch.create","originator":"anonymous","input":{"remoteDevice":"Phone","message":"text"}}`)
	req, fault := Decode(frozen)
	if fault != nil || !matchesDoorDispatch(req, frozen) {
		t.Fatal("frozen dispatch rejected")
	}
	changed := req
	changed.Identity = new("22222222-2222-4222-8222-222222222222")
	changed.Anonymous = false
	if matchesDoorDispatch(changed, frozen) {
		t.Fatal("member substituted for anonymous originator")
	}
	changed = req
	changed.Input = jsontext.Value(`{"remoteDevice":"Other","message":"text"}`)
	if matchesDoorDispatch(changed, frozen) {
		t.Fatal("changed metadata accepted")
	}
}

func TestPassthroughNeedsAPerson(t *testing.T) {
	for _, check := range []func(context.Context) bool{nil, func(context.Context) bool { return false }} {
		s := requestSession{isPerson: check}
		in := core.DispatchInput{Mode: core.RequestDeliveryPassthrough}
		in.Originator.IdentityID = new(core.IdentityID("person"))
		if fault := s.checkDispatchDelivery(t.Context(), in, DispatchSettings{}); fault == nil || fault.Code != "PASSTHROUGH_NOT_ALLOWED" {
			t.Fatal(fault)
		}
	}
}
