package orchestration

import (
	"context"
	json "encoding/json/v2"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type jobWriteStore struct {
	query    core.OrchJobWriteQuery
	fence    core.OrchJobWriteFence
	writes   []core.OrchJobWrite
	rejected error
}

func (s *jobWriteStore) ReadJobWriteFence(_ context.Context, query core.OrchJobWriteQuery) (core.OrchJobWriteFence, error) {
	s.query = query
	fence := s.fence
	fence.Query = query
	return fence, nil
}

func (s *jobWriteStore) CheckJobWrite(context.Context, core.OrchJobWrite) error { return nil }

func (s *jobWriteStore) CheckJobSend(context.Context, string, *core.JobActor) error { return nil }

func (s *jobWriteStore) HoldJob(context.Context, core.OrchJobHold) (core.OrchJobWriteResult, error) {
	return core.OrchJobWriteResult{}, nil
}

func (s *jobWriteStore) ApplyJobWrite(_ context.Context, write core.OrchJobWrite) (core.OrchJobWriteResult, error) {
	s.writes = append(s.writes, write)
	return core.OrchJobWriteResult{}, s.rejected
}

func TestJobWritePreviewUsesNativeDigestAndRetainsExactMessage(t *testing.T) {
	raw := []byte(`{"phase":"preview","mutation":{"kind":"job.add","candidate":{"ownerIdentityId":null,"squadRoomId":null,"title":"<standup>","message":"  hello\u0000雪\r\n\u2028>& x\u2029","schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0}}}}`)
	query, ok := DecodeJobWrite(raw)
	if !ok {
		t.Fatal("native job-write preview refused")
	}
	const at = 1_795_914_413_690
	store := &jobWriteStore{}
	preview, failure := PreviewJobWrite(t.Context(), store, nil, query.Mutation, nil, at)
	const digest = "88afc8e2a0690e1a8598efbaabf4c4b669e23047a4bfda9547d4686b6bbc6e19"
	if failure != nil || preview.PreviewDigest != digest || preview.Before != nil || preview.After == nil ||
		preview.After.Message != "  hello\x00雪\r\n\u2028>& x\u2029" || preview.After.ManualPause == nil ||
		preview.After.ManualPause.AtMs != at || preview.After.ManualPause.By != "no owner" || len(store.writes) != 0 {
		actual, _ := json.Marshal(preview)
		t.Fatalf("native add preview = %s, failure = %+v", actual, failure)
	}
	store.fence.Revision = 1
	_, failure = ApplyJobWrite(t.Context(), store, nil, query.Mutation, preview.Approval(), nil, at+100)
	if failure == nil || failure.Code != "ORCH_CONFLICT" || len(store.writes) != 0 {
		t.Fatalf("published after fence changed: writes=%+v failure=%+v", store.writes, failure)
	}
	store.fence.Revision = 0
	store.rejected = &core.RequestFailure{Code: "ORCH_CONFLICT", Message: "Not saved: the job or the settings changed at the same moment. Run the command again.", Status: 5}
	_, failure = ApplyJobWrite(t.Context(), store, nil, query.Mutation, preview.Approval(), nil, at+100)
	if failure != store.rejected || len(store.writes) != 1 || store.writes[0].Expected.Revision != 0 || store.writes[0].Expected.Query.JobID != nil ||
		store.writes[0].Definition == nil || store.writes[0].Definition.Message != preview.After.Message {
		t.Fatalf("atomic writer fence was not preserved: writes=%+v failure=%+v", store.writes, failure)
	}
}

func TestJobWriteAdmissionRejectsExtraFieldsAndMissingConsent(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	const preview = `{"phase":"preview","mutation":{"kind":"job.resume","jobId":"` + id + `","revision":1}`
	for _, input := range []string{
		preview + `,"consent":false}`,
		preview + `,"consent":null}`,
		`{"phase":"apply","mutation":{"kind":"job.resume","jobId":"` + id + `","revision":1},"expectedConfigurationRevision":0,"previewAtMs":1,"previewDigest":"bad","consent":true}`,
		`{"phase":"preview","mutation":{"kind":"job.resume","jobId":"` + id + `","revision":1,"by":null}}`,
		`{"phase":"preview","mutation":{"kind":"job.add","candidate":{"message":"x","schedule":{"kind":"every","zone":"UTC","seconds":1,"anchorMs":0,"on":null}}}}`,
		`{"phase":"preview","mutation":{"kind":"job.add","candidate":{"message":"x","schedule":{"kind":"every","zone":"UTC","seconds":1}}}}`,
	} {
		if _, ok := DecodeJobWrite([]byte(input)); ok {
			t.Fatalf("invalid write admitted: %s", input)
		}
	}
}
