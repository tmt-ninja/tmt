package orchestration

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Maps last_representable_revision_can_run_but_larger_values_refuse.
func TestJobRunAdmitsMaximumSafeRevisionAndExactSignedSlot(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	document := func(revision uint64, slot int64) []byte {
		return fmt.Appendf(nil, `{"jobId":%q,"revision":%d,"slotMs":%d}`, id, revision, slot)
	}
	for _, slot := range []int64{-core.MaxJSSafeInteger, 0, core.MaxJSSafeInteger} {
		got, ok := DecodeJobRun(document(core.MaxJSSafeInteger, slot))
		if !ok || got.Revision != core.MaxJSSafeInteger || got.SlotMs != slot {
			t.Fatalf("safe revision and slot refused: %+v, ok=%v", got, ok)
		}
	}
	for _, raw := range [][]byte{
		document(core.MaxJSSafeInteger+1, 0), document(1, -core.MaxJSSafeInteger-1),
		document(1, core.MaxJSSafeInteger+1),
	} {
		if _, ok := DecodeJobRun(raw); ok {
			t.Fatalf("unsafe job run admitted: %s", raw)
		}
	}
}

func TestJobRunManualAdmissionRequiresExplicitConsent(t *testing.T) {
	const keys = `{"jobId":"11111111-1111-4111-8111-111111111111","revision":1,"slotMs":0`
	const operation = `,"manualOperationId":"22222222-2222-4222-8222-222222222222"`
	for _, raw := range []string{
		keys + operation + "}",
		keys + operation + `,"consent":false}`,
		keys + operation + `,"consent":null}`,
		keys + `,"message":"substitute"}`,
		keys + `,"slotMs":1}`,
		keys + strings.Repeat(" ", jobRunInputLimit) + "}",
	} {
		if _, ok := DecodeJobRun([]byte(raw)); ok {
			t.Fatalf("invalid manual run admitted: %.180s", raw)
		}
	}
	got, ok := DecodeJobRun([]byte(keys + operation + `,"consent":true}`))
	if !ok || got.ManualOperationID == nil || !got.ManualOperationID.Valid() || got.SlotMs != 0 {
		t.Fatalf("exact manual operation refused: %+v, ok=%v", got, ok)
	}
}
