package api

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestJobRunAPIAdmitsExactInputBeforeOpeningStorage(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
	var calls int
	s := requestSession{root: root, executeJob: func(_ context.Context, _ *storage.Storage, request orchestration.JobRunRequest, actor core.Originator, _ *core.JobActor) (orchestration.JobRunView, *core.RequestFailure) {
		calls++
		if request.Revision != core.MaxJSSafeInteger || request.SlotMs != -core.MaxJSSafeInteger ||
			request.ManualOperationID != nil || actor.Kind != core.OriginatorUnknown {
			t.Fatalf("run input = %+v, actor = %+v", request, actor)
		}
		return orchestration.JobRunView{SchemaVersion: 1, JobID: request.JobID, Outcome: core.OrchJobRunPaused}, nil
	}}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	const input = `"jobId":"11111111-1111-4111-8111-111111111111","revision":9007199254740991,"slotMs":-9007199254740991`
	for _, request := range []string{
		`{"version":1,"operation":"orchestration.job.run","input":{` + input + `}}`,
		`{"version":1,"operation":"orchestration.job.run","originator":"anonymous","input":{` + input + `,"manualOperationId":"22222222-2222-4222-8222-222222222222"}}`,
	} {
		got, err := s.respond([]byte(request))
		if err != nil || got.Status != 1 || !bytes.Contains(got.Body, []byte(`"code":"API_INPUT_INVALID"`)) {
			t.Fatalf("unadmitted run: (%d) %s, err=%v", got.Status, got.Body, err)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) || calls != 0 {
		t.Fatalf("invalid run opened storage: calls=%d err=%v", calls, err)
	}
	got, err := s.respond([]byte(`{"version":1,"operation":"orchestration.job.run","originator":"anonymous","input":{` + input + `}}`))
	if err != nil || got.Status != 0 || !bytes.Contains(got.Body, []byte(`"outcome":"paused"`)) || calls != 1 {
		t.Fatalf("admitted run: (%d) %s calls=%d err=%v", got.Status, got.Body, calls, err)
	}
}
