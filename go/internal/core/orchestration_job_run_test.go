package core

import "testing"

func TestImportedJobSlotKeepsNativeOperationUUID(t *testing.T) {
	job := OrchJob{ID: "11111111-1111-4111-8111-111111111111", Revision: 1,
		Legacy: &OrchJobLegacy{RoomID: "11111111-1111-4111-8111-111111111111", CronID: 1}}
	const slot = 1_700_000_000_000
	got := OrchJobOperationID(job, slot)
	if got != "b17e22b9-5806-8721-984c-36c414c6f81b" {
		t.Fatalf("imported slot ID = %q", got)
	}
	job.Revision++
	if again := OrchJobOperationID(job, slot); again != got {
		t.Fatalf("revision changed the imported slot ID: %q", again)
	}
}
