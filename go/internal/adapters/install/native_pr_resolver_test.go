package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

const fixtureNativePRPull = ` {
	"number":234,"state":"open",
	"base":{"repo":{"id":1118285740}},
	"head":{"repo":{"id":1118285740,"full_name":"tmt-ninja/tmt"},"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	"labels":[{"name":"rc-build","id":19},{"name":"ordinary","id":20}]
} `

const fixtureNativePREnabled = `{"label":{"name":"rc-build"},"id":6202,"event":"labeled","created_at":"2026-10-06T15:00:00Z"}`
const fixtureNativePRDisabled = `{"label":{"name":"rc-build"},"id":6201,"event":"unlabeled","created_at":"2026-10-06T14:00:00Z"}`

func TestNativePRInitialObservationUsesExactRoutesAndOriginalBytes(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	pull := []byte(fixtureNativePRPull)
	timeline := []byte("[" + fixtureNativePREnabled + "," + fixtureNativePRDisabled + "]")
	routes := []string{"/pulls/234", "/issues/234/timeline?per_page=100&page=1"}
	expectedLimit := nativePRMetadataLimit
	calls := 0
	api := newNativePRMetadataReader(func(ctx context.Context, url, accept string, limit int) ([]byte, string, error) {
		requestDeadline, hasDeadline := ctx.Deadline()
		if calls >= len(routes) || url != nativePRAPIRoot+routes[calls] ||
			accept != "application/vnd.github+json" || !hasDeadline || !requestDeadline.Equal(deadline) ||
			limit != expectedLimit {
			t.Fatalf("unexpected metadata observation %d: %q %q limit=%d deadline=%v", calls, url, accept, limit, requestDeadline)
		}
		body := [][]byte{pull, timeline}[calls]
		calls++
		expectedLimit -= len(body)
		return body, "", nil
	}, deadline)
	got, err := readNativePRInitialObservation(t.Context(), api, 234)
	wantEpoch := nativePREligibility{
		Label: "rc-build", LabelID: 19, EnabledEventID: 6202,
		EnabledAtMS: uint64(time.Date(2026, 10, 6, 15, 0, 0, 0, time.UTC).UnixMilli()),
	}
	if err != nil || calls != 2 || got.head != strings.Repeat("a", 40) || got.epoch != wantEpoch ||
		!bytes.Equal(got.pull, pull) || !bytes.Equal(got.timeline, timeline) {
		t.Fatalf("initial observation = %+v, %v, %d calls", got, err, calls)
	}
	pull[0], timeline[0] = 'x', 'x'
	if string(got.pull) != fixtureNativePRPull || string(got.timeline) != "["+fixtureNativePREnabled+","+fixtureNativePRDisabled+"]" {
		t.Fatal("recorded evidence aliases response buffers")
	}
}

func TestNativePRInitialObservationRefusalOrder(t *testing.T) {
	const ineligible = "PR is closed, disabled, ineligible or outside the official repository."
	const ambiguous = "PR eligibility timeline is missing, ambiguous or inconsistent."
	const timestamp = "Eligibility timestamp must be canonical UTC seconds."
	for _, test := range []struct {
		name, pull, timeline, want string
		calls                      int
	}{
		{"closed before timeline", strings.Replace(fixtureNativePRPull, `"open"`, `"closed"`, 1), "", ineligible, 1},
		{"wrong PR", strings.Replace(fixtureNativePRPull, "234", "235", 1), "", ineligible, 1},
		{"fork", strings.Replace(fixtureNativePRPull, `"full_name":"tmt-ninja/tmt"`, `"full_name":"fork/tmt"`, 1), "", ineligible, 1},
		{"foreign base", strings.Replace(fixtureNativePRPull, "1118285740", "100", 1), "", ineligible, 1},
		{"disabled", strings.Replace(fixtureNativePRPull, "rc-build", "other", 1), "", ineligible, 1},
		{"duplicate opt-in labels", strings.Replace(fixtureNativePRPull, "ordinary", "rc-build", 1), "", ineligible, 1},
		{"unknown head", strings.Replace(fixtureNativePRPull, strings.Repeat("a", 40), strings.Repeat("A", 40), 1), "", "PR head identity is unknown.", 1},
		{"head has wrong type", strings.Replace(fixtureNativePRPull, `"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, `"sha":false`, 1), "", errInvalidNativePRAPIText.Error(), 1},
		{"label ID above safe maximum", strings.Replace(fixtureNativePRPull, `"id":19`, `"id":9007199254740992`, 1), "[]", errInvalidNativePRAPIIdentity.Error(), 2},
		{"missing transitions", fixtureNativePRPull, "[]", ambiguous, 2},
		{"duplicate event", fixtureNativePRPull, "[" + fixtureNativePREnabled + "," + fixtureNativePREnabled + "]", ambiguous, 2},
		{"tied latest transition", fixtureNativePRPull, "[" + fixtureNativePREnabled + "," + strings.Replace(fixtureNativePRDisabled, "14:00:00", "15:00:00", 1) + "]", ambiguous, 2},
		{"removed eligibility", fixtureNativePRPull, "[" + fixtureNativePRDisabled + "]", ambiguous, 2},
		{"UTC offset", fixtureNativePRPull, "[" + strings.Replace(fixtureNativePREnabled, "00Z", "00+00:00", 1) + "]", ambiguous, 2},
		{"invalid calendar date", fixtureNativePRPull, "[" + strings.Replace(fixtureNativePREnabled, "10-06", "02-30", 1) + "]", timestamp, 2},
		{"too many events", fixtureNativePRPull, "[" + strings.Repeat("{},", 100) + "{}]", ambiguous, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			api := newNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
				calls++
				switch calls {
				case 1:
					return []byte(test.pull), "", nil
				case 2:
					return []byte(test.timeline), "", nil
				default:
					t.Fatal("unexpected additional request")
					return nil, "", nil
				}
			}, time.Now().Add(time.Minute))
			got, err := readNativePRInitialObservation(t.Context(), api, 234)
			if err == nil || err.Error() != test.want || calls != test.calls || got.head != "" || got.pull != nil || got.timeline != nil {
				t.Fatalf("refusal = %+v, %v, %d calls, want nil evidence, %q, %d", got, err, calls, test.want, test.calls)
			}
		})
	}
}

func TestNativePRMetadataLimits(t *testing.T) {
	const limit = "PR candidate metadata discovery exceeds its bound."
	t.Run("request count", func(t *testing.T) {
		calls := 0
		api := newNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
			calls++
			return []byte("{}"), "", nil
		}, time.Now().Add(time.Minute))
		for range 32 {
			if _, err := api.metadata(t.Context(), "pulls/234"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := api.metadata(t.Context(), "pulls/234"); err == nil || err.Error() != limit || calls != 32 {
			t.Fatalf("request cap: %v after %d calls", err, calls)
		}
	})
	t.Run("cumulative byte bound", func(t *testing.T) {
		calls := 0
		body := append([]byte("{}"), bytes.Repeat([]byte(" "), nativePRMetadataLimit/2-2)...)
		api := newNativePRMetadataReader(func(_ context.Context, _, _ string, maximum int) ([]byte, string, error) {
			if maximum != nativePRMetadataLimit-calls*len(body) {
				t.Fatalf("GET limit = %d", maximum)
			}
			calls++
			return body, "", nil
		}, time.Now().Add(time.Minute))
		for range 2 {
			if _, err := api.metadata(t.Context(), "pulls/234"); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := api.metadata(t.Context(), "pulls/234"); err == nil || err.Error() != limit || calls != 2 {
			t.Fatalf("byte cap: %v after %d calls", err, calls)
		}
	})
	t.Run("deadline before GET", func(t *testing.T) {
		api := newNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
			t.Fatal("expired observation reached the transport")
			return nil, "", nil
		}, time.Now().Add(-time.Second))
		if _, err := api.metadata(t.Context(), "pulls/234"); err == nil || err.Error() != limit {
			t.Fatalf("deadline refusal: %v", err)
		}
	})
	for _, test := range []struct {
		name, body, link, want string
		getErr                 error
	}{
		{name: "no pagination", body: "not JSON", link: "next page", want: "PR candidate metadata inventory is incomplete."},
		{name: "oversized response", body: strings.Repeat(" ", nativePRMetadataLimit+1), want: "PR candidate metadata exceeds its byte bound."},
		{name: "duplicate nested key", body: `{"item":{"id":1,"id":2}}`, want: errInvalidNativePRJSON.Error()},
		{name: "trailing document", body: "{} []", want: errInvalidNativePRJSON.Error()},
		{name: "transport error without retry", getErr: errors.New("fixture transport refusal"), want: "fixture transport refusal"},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			api := newNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
				calls++
				return []byte(test.body), test.link, test.getErr
			}, time.Now().Add(time.Minute))
			if got, err := api.metadata(t.Context(), "pulls/234"); got != nil || err == nil || err.Error() != test.want || calls != 1 {
				t.Fatalf("metadata refusal = %v, %v, %d calls, want nil, %q, 1", got, err, calls, test.want)
			}
		})
	}
}

const fixturePRCatalogName = "tmt-pr-rc-catalog-v2-pr234"
const fixturePRInventoryRoute = "actions/artifacts?name=" + fixturePRCatalogName + "&per_page=100&page=1"
const fixturePRWorkflowRoute = "actions/workflows/380603134"

func fixturePRArtifact(id, runID uint64, name string, size uint64, digest string) string {
	return fmt.Sprintf(`{"id":%d,"name":%q,"expired":false,"size_in_bytes":%d,"digest":%q,"workflow_run":{"id":%d,"repository_id":1118285740,"head_repository_id":1118285740,"head_branch":"main","head_sha":%q}}`,
		id, name, size, "sha256:"+digest, runID, strings.Repeat("b", 40))
}

func fixturePRRun(runID, workflow uint64) string {
	return fmt.Sprintf(`{"id":%d,"repository":{"id":1118285740},"head_repository":{"id":1118285740},"workflow_id":%d,"head_sha":%q,"path":".github/workflows/pr-rc.yml","run_attempt":2,"event":"workflow_dispatch","head_branch":"main","status":"completed","conclusion":"success"}`,
		runID, workflow, strings.Repeat("b", 40))
}

func fixturePRInventory(entries ...string) string {
	return fmt.Sprintf(`{"total_count":%d,"artifacts":[%s]}`, len(entries), strings.Join(entries, ","))
}

func TestSelectNativePRCatalogMetadata(t *testing.T) {
	const workflow = `{"id":380603134,"path":".github/workflows/pr-rc.yml"}`
	digest := strings.Repeat("c", 64)
	older := fixturePRArtifact(8200, 9000, fixturePRCatalogName, 17, digest)
	chosen := fixturePRArtifact(8201, 9001, fixturePRCatalogName, 19, digest)
	unrelated := fixturePRArtifact(8202, 9002, fixturePRCatalogName, 21, digest)
	inventory := fixturePRInventory(older, chosen, unrelated)
	const trustedRun = "actions/runs/9001"
	const catalogRoute = "actions/artifacts/8201"

	for _, test := range []struct {
		name, inventory, run, workflow, metadata, want string
		calls                                          []string
	}{
		{"newest reviewed workflow after unrelated run", inventory, "", workflow, " " + chosen + "\n", "",
			[]string{fixturePRInventoryRoute, "actions/runs/9002", trustedRun, fixturePRWorkflowRoute, catalogRoute}},
		{"trusted failure does not fall back", fixturePRInventory(older, chosen),
			strings.Replace(fixturePRRun(9001, nativePRWorkflowID), "success", "failure", 1), "", "", "Newest trusted PR producer is not complete and successful.",
			[]string{fixturePRInventoryRoute, trustedRun}},
		{"duplicate trusted catalogs", fixturePRInventory(older, chosen, fixturePRArtifact(8301, 9001, fixturePRCatalogName, 19, digest)), "", "", "",
			"Newest trusted generation has duplicate catalogs.", []string{fixturePRInventoryRoute, trustedRun}},
		{"workflow path changed", fixturePRInventory(chosen), "", strings.Replace(workflow, "pr-rc.yml", "other.yml", 1), "",
			"PR producer workflow identity does not match pr-rc.yml.", []string{fixturePRInventoryRoute, trustedRun, fixturePRWorkflowRoute}},
		{"metadata drift before availability", fixturePRInventory(chosen), "", workflow, strings.Replace(chosen, "false", "true", 1),
			"Catalog metadata changed during discovery.", []string{fixturePRInventoryRoute, trustedRun, fixturePRWorkflowRoute, catalogRoute}},
		{"expired trusted catalog", fixturePRInventory(older, strings.Replace(chosen, "false", "true", 1)), "", workflow, strings.Replace(chosen, "false", "true", 1),
			"Selected PR artifact membership or availability does not match.", []string{fixturePRInventoryRoute, trustedRun, fixturePRWorkflowRoute, catalogRoute}},
		{"no trusted run", fixturePRInventory(unrelated), "", "", "", "No approved PR candidate is available for the current head.",
			[]string{fixturePRInventoryRoute, "actions/runs/9002"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			responses := map[string]string{
				fixturePRInventoryRoute: test.inventory, "actions/runs/9002": fixturePRRun(9002, 701),
				trustedRun: fixturePRRun(9001, nativePRWorkflowID), fixturePRWorkflowRoute: test.workflow, catalogRoute: test.metadata,
			}
			if test.run != "" {
				responses[trustedRun] = test.run
			}
			api := newNativePRMetadataReader(func(_ context.Context, url, _ string, _ int) ([]byte, string, error) {
				if calls >= len(test.calls) || url != nativePRAPIRoot+"/"+test.calls[calls] {
					t.Fatalf("unexpected request %d: %s", calls, url)
				}
				route := test.calls[calls]
				calls++
				return []byte(responses[route]), "", nil
			}, time.Now().Add(time.Minute))
			got, err := selectNativePRCatalogMetadata(t.Context(), api, 234)
			if calls != len(test.calls) {
				t.Fatalf("selection issued %d of %d expected requests: %v", calls, len(test.calls), err)
			}
			if test.want != "" {
				if err == nil || err.Error() != test.want || got.catalogID != 0 {
					t.Fatalf("refusal = %+v, %v, want %q", got, err, test.want)
				}
				return
			}
			if err != nil || got.catalogID != 8201 || got.producer.id != 9001 || got.producer.attempt != 2 ||
				string(got.inventory) != inventory || string(got.run) != responses[trustedRun] || string(got.metadata) != test.metadata {
				t.Fatalf("selection = %+v, %v", got, err)
			}
		})
	}
}

func TestNativePRCatalogInventoryBoundsAndMetadataEquality(t *testing.T) {
	digest := strings.Repeat("c", 64)
	entry := fixturePRArtifact(8201, 9001, fixturePRCatalogName, 19, digest)
	var nineRuns []string
	for i := range uint64(9) {
		nineRuns = append(nineRuns, fixturePRArtifact(8201+i, 9001+i, fixturePRCatalogName, 19, digest))
	}
	for _, test := range []struct{ name, body, want string }{
		{"incomplete count", strings.Replace(fixturePRInventory(entry), `"total_count":1`, `"total_count":2`, 1), "Named PR catalog inventory is incomplete or excessive."},
		{"duplicate artifact ID", fixturePRInventory(entry, entry), "Ambiguous PR catalog artifact inventory."},
		{"wrong repository", fixturePRInventory(strings.Replace(entry, "1118285740", "9", 1)), "Ambiguous PR catalog artifact inventory."},
		{"overbound generations", fixturePRInventory(nineRuns...), "PR catalog run inventory exceeds its bound."},
	} {
		t.Run(test.name, func(t *testing.T) {
			api := newNativePRMetadataReader(func(_ context.Context, url, _ string, _ int) ([]byte, string, error) {
				if url != nativePRAPIRoot+"/"+fixturePRInventoryRoute {
					t.Fatal("invalid inventory reached later requests")
				}
				return []byte(test.body), "", nil
			}, time.Now().Add(time.Minute))
			if got, err := selectNativePRCatalogMetadata(t.Context(), api, 234); got.catalogID != 0 || err == nil || err.Error() != test.want {
				t.Fatalf("got %+v, %v, want %q", got, err, test.want)
			}
		})
	}
	if !sameNativePRMetadata([]byte(`{"id":9007199254740993,"x":[1,2]}`), []byte(`{"x":[1,2],"id":9007199254740993}`)) ||
		sameNativePRMetadata([]byte(`{"id":9007199254740993}`), []byte(`{"id":9007199254740992}`)) ||
		sameNativePRMetadata([]byte(`{"x":[1,2]}`), []byte(`{"x":[2,1]}`)) {
		t.Fatal("metadata comparison lost object-order, array-order or integer semantics")
	}
}
