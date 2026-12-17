package api

import (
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
