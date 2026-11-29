package tick

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type clockJobStore struct {
	ports.OrchReader
	schema uint64
	page   core.OrchJobReadPage
	query  core.OrchJobQuery
}

func (s *clockJobStore) SchemaVersion(context.Context) (uint64, error) { return s.schema, nil }

func (s *clockJobStore) ReadJobs(_ context.Context, query core.OrchJobQuery) (core.OrchJobReadPage, error) {
	s.query = query
	return s.page, nil
}

type clockJobProcess struct {
	calls  []ports.ProcessSpec
	output ports.Bounded
	err    error
}

func (p *clockJobProcess) Run(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	p.calls = append(p.calls, spec)
	return p.output, p.err
}

func TestClockJobPortAdmitsExactSlotAndFencesSchema(t *testing.T) {
	now := time.Now()
	lease, err := Acquire(home.Root{Dir: t.TempDir()}, "once", "test", nil, uint64(now.UnixMilli()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := lease.Close(); err != nil {
			t.Error(err)
		}
	})
	const id = "11111111-1111-4111-8111-111111111111"
	store := &clockJobStore{schema: 3}
	process := &clockJobProcess{output: ports.Bounded{Stdout: []byte(
		`{"schemaVersion":1,"jobId":"` + id + `","outcome":"accepted","created":false}`,
	)}}
	boundary := now.Add(time.Minute)
	port := clockJobPort{
		ScheduledJobs: ScheduledJobs{Storage: store, Lease: lease, SchemaVersion: store.schema, Runner: process,
			Executable: "/fixture/tmt", Env: []string{"TEST_FIXTURE=1"}},
		ctx: t.Context(), boundary: boundary, boundaryMs: uint64(boundary.UnixMilli()),
	}
	result, err := port.run(core.OrchJob{ID: id, Revision: 7}, -5)
	if err != nil || result.Created == nil || *result.Created || len(process.calls) != 1 {
		t.Fatalf("scheduled result %+v, calls %d, error %v", result, len(process.calls), err)
	}
	call := process.calls[0]
	if call.Path != port.Executable || !slices.Equal(call.Args, []string{"api"}) || !slices.Equal(call.Env, port.Env) ||
		call.Timeout != 15*time.Second || call.MaxOut != 1024*1024 ||
		string(call.Stdin) != `{"version":1,"operation":"orchestration.job.run","originator":"anonymous","input":{"jobId":"`+id+`","revision":7,"slotMs":-5}}` {
		t.Fatalf("scheduled subprocess %+v, input %s", call, call.Stdin)
	}
	store.schema++
	if _, err := port.run(core.OrchJob{ID: id}, -5); !errors.Is(err, errSchemaChanged) || len(process.calls) != 1 {
		t.Fatalf("schema changed: error %v, calls %d", err, len(process.calls))
	}
	store.schema--
	owner := core.IdentityID("22222222-2222-4222-8222-222222222222")
	zone := "UTC"
	store.page = core.OrchJobReadPage{
		Items: []core.OrchJob{{ID: id, Revision: 7, OwnerAvailable: true, OwnerID: &owner,
			Schedule: core.OrchJobSchedule{Kind: core.OrchJobEvery, Zone: zone, Seconds: 10}}},
		Policy: core.OrchPolicySnapshot{TimeZone: &zone, Identities: map[core.IdentityID]core.Name{owner: "Owner"}},
	}
	window := tickScheduleWindow(t, 100_000, true)
	report, err := window.RunScheduledJobs(t.Context(), port.ScheduledJobs, 115_000, boundary, uint64(boundary.UnixMilli()))
	if err != nil || !report.Complete || report.Recovered != 1 || report.Accepted != 0 || len(process.calls) != 2 ||
		store.query != (core.OrchJobQuery{Limit: 128, NowMs: 115_000}) {
		t.Fatalf("scheduled scan %+v, calls %d, query %+v, error %v", report, len(process.calls), store.query, err)
	}
}

func TestScheduledJobChildRequiresExactEvidence(t *testing.T) {
	for _, test := range []struct {
		status   int
		body     string
		wantCode string
	}{
		{0, `{"schemaVersion":1,"jobId":"other","outcome":"paused"}`, "TICK_PROTOCOL_INVALID"},
		{0, `{"schemaVersion":2,"jobId":"expected","outcome":"paused"}`, "TICK_PROTOCOL_INVALID"},
		{1, `{"error":{"code":"ORCH_CONFLICT"}}`, "ORCH_CONFLICT"},
		{1, `{"error":{"code":"detail that cannot be trusted"}}`, "TICK_PROTOCOL_INVALID"},
		{1, "", "TICK_CALL_UNCONFIRMED"},
	} {
		_, err := decodeJobChild("expected", ports.Bounded{ExitCode: test.status, Stdout: []byte(test.body)})
		if err == nil || jobFailureCode(err) != test.wantCode {
			t.Fatalf("child %d %s: %v, want %s", test.status, test.body, err, test.wantCode)
		}
	}
}
