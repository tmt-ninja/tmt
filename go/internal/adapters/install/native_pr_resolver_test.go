package install

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

const fixtureNativePRPull = ` {
	"number":234,"state":"open",
	"base":{"repo":{"id":1118285740}},
	"head":{"repo":{"id":1118285740,"full_name":"tmt-ninja/tmt"},"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	"labels":[{"name":"rc-build","id":19},{"name":"ordinary","id":20}]
} `

const fixtureNativePREnabled = `{"label":{"name":"rc-build"},"id":6202,"event":"labeled","created_at":"2026-10-06T15:00:00Z"}`
const fixtureNativePRDisabled = `{"label":{"name":"rc-build"},"id":6201,"event":"unlabeled","created_at":"2026-10-06T14:00:00Z"}`

func fixtureNativePRMetadataReader(get nativePRMetadataGET, deadline time.Time) *nativePRMetadataReader {
	return newNativePRMetadataReader(get, func(ctx context.Context, url string, limit int) ([]byte, error) {
		body, _, err := get(ctx, url, "application/vnd.github+json", limit)
		return body, err
	}, deadline)
}

func TestNativePRInitialObservationUsesExactRoutesAndOriginalBytes(t *testing.T) {
	deadline := time.Now().Add(time.Minute)
	pull := []byte(fixtureNativePRPull)
	timeline := []byte("[" + fixtureNativePREnabled + "," + fixtureNativePRDisabled + "]")
	routes := []string{"/pulls/234", "/issues/234/timeline?per_page=100&page=1"}
	expectedLimit := nativePRMetadataLimit
	calls := 0
	api := fixtureNativePRMetadataReader(func(ctx context.Context, url, accept string, limit int) ([]byte, string, error) {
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
			api := fixtureNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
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
		api := fixtureNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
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
		api := fixtureNativePRMetadataReader(func(_ context.Context, _, _ string, maximum int) ([]byte, string, error) {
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
		api := fixtureNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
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
			api := fixtureNativePRMetadataReader(func(_ context.Context, _, _ string, _ int) ([]byte, string, error) {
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
			api := fixtureNativePRMetadataReader(func(_ context.Context, url, _ string, _ int) ([]byte, string, error) {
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
			api := fixtureNativePRMetadataReader(func(_ context.Context, url, _ string, _ int) ([]byte, string, error) {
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

// fixturePRLinuxCLIPayload is the payload artifact ID fixturePRCatalogDocument
// gives the CLI's x86_64-unknown-linux-musl candidate, its last CLI target.
const fixturePRLinuxCLIPayload = uint64(1000 + len(nativePRTargets) - 1)

func fixturePRCatalogDocument() nativePRCatalog {
	evidence, _ := testHistoricalActionsEvidence()
	evidence.Producer.WorkflowID = nativePRWorkflowID
	var candidates []nativePRCandidate
	for _, product := range []string{"cli", "ops"} {
		for _, target := range nativePRTargets {
			candidate := evidence.Candidate
			candidate.Product, candidate.Target = product, target
			candidate.ApplicationSchema.Product = product
			candidate.Archive.Name = "tmt-" + product + "-" + target + ".tar.gz"
			candidate.PayloadArtifact.ID = 1000 + uint64(len(candidates))
			candidate.PayloadArtifact.Name = fmt.Sprintf("tmt-pr-rc-payload-v2-pr42-%s-%s-9001-a2", product, target)
			candidates = append(candidates, candidate)
		}
	}
	return nativePRCatalog{
		SchemaVersion: 2, Kind: "tmt-pr-rc-catalog", Repository: "tmt-ninja/tmt",
		PR: 42, HeadSHA: evidence.HeadSHA, Producer: evidence.Producer,
		Eligibility: evidence.Eligibility, PublishedAtMS: 1000, ExpiresAtMS: 4000, Candidates: candidates,
	}
}

func fixturePRCatalogZIP(t *testing.T, name string, flags uint16, mode fs.FileMode, contents []byte, extra bool) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	header := &zip.FileHeader{Name: name, Method: zip.Deflate, Flags: flags}
	header.SetMode(mode)
	member, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(contents); err != nil {
		t.Fatal(err)
	}
	if extra {
		if _, err := writer.Create("extra"); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

func TestNativePRCatalogZIPFixedInventory(t *testing.T) {
	content := []byte(" {\n\t\"schema_version\":2\n} ")
	valid := fixturePRCatalogZIP(t, "catalog.json", 0, 0644, content, false)
	if got, err := readNativePRCatalogZIP(valid); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("fixed ZIP member = %q, %v", got, err)
	}
	multidisk := bytes.Clone(valid)
	multidisk[len(multidisk)-22+4] = 1
	wrongCount := bytes.Clone(valid)
	wrongCount[len(wrongCount)-22+10] = 255
	wrongOffset := bytes.Clone(valid)
	wrongOffset[len(wrongOffset)-22+16]++
	for _, test := range []struct {
		name string
		body []byte
		want string
	}{
		{"multiple disks", multidisk, "Invalid or excessive Actions ZIP inventory."},
		{"wrong count", wrongCount, "Invalid or excessive Actions ZIP inventory."},
		{"wrong central offset", wrongOffset, "Invalid or excessive Actions ZIP inventory."},
		{"extra member", fixturePRCatalogZIP(t, "catalog.json", 0, 0644, content, true), "Invalid or excessive Actions ZIP inventory."},
		{"trailing bytes", append(bytes.Clone(valid), 'x'), "Invalid or excessive Actions ZIP inventory."},
		{"traversal", fixturePRCatalogZIP(t, "../catalog.json", 0, 0644, content, false), "Invalid Actions catalog ZIP."},
		{"symlink", fixturePRCatalogZIP(t, "catalog.json", 0, fs.ModeSymlink|0777, content, false), "Invalid Actions catalog ZIP."},
		{"special mode", fixturePRCatalogZIP(t, "catalog.json", 0, fs.ModeSetuid|0755, content, false), "Invalid Actions catalog ZIP."},
		{"encryption", fixturePRCatalogZIP(t, "catalog.json", 1, 0644, content, false), "Invalid Actions catalog ZIP."},
		{"empty", fixturePRCatalogZIP(t, "catalog.json", 0, 0644, nil, false), "Invalid Actions catalog ZIP."},
		{"expansion cap", fixturePRCatalogZIP(t, "catalog.json", 0, 0644, bytes.Repeat([]byte("x"), nativePRCatalogMax+1), false), "Invalid Actions catalog ZIP."},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, err := readNativePRCatalogZIP(test.body); got != nil || err == nil || err.Error() != test.want {
				t.Fatalf("catalog ZIP = %q, %v, want nil, %q", got, err, test.want)
			}
		})
	}
}

func TestNativePRCatalogRequiresExactProductCoverage(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*nativePRCatalog)
		want string
	}{
		{name: "CLI and validated extension group"},
		{"missing extension target", func(c *nativePRCatalog) { c.Candidates = c.Candidates[:len(c.Candidates)-1] }, "PR product verification does not cover all native targets."},
		{"mismatched preparation", func(c *nativePRCatalog) { c.Candidates[3].Verification.PrepareRunID++ }, "PR product verification does not cover all native targets."},
		{"duplicate payload", func(c *nativePRCatalog) { c.Candidates[1].PayloadArtifact.ID = c.Candidates[0].PayloadArtifact.ID }, "Duplicate or unordered PR candidate."},
		{"unsorted target", func(c *nativePRCatalog) { c.Candidates[0], c.Candidates[1] = c.Candidates[1], c.Candidates[0] }, "Duplicate or unordered PR candidate."},
		{"expired catalog", func(c *nativePRCatalog) { c.ExpiresAtMS = 2000 }, "PR catalog source, producer or availability evidence does not match."},
		{"producer identity", func(c *nativePRCatalog) { c.Producer.WorkflowID++ }, "PR catalog source, producer or availability evidence does not match."},
	} {
		t.Run(test.name, func(t *testing.T) {
			catalog := fixturePRCatalogDocument()
			if test.edit != nil {
				test.edit(&catalog)
			}
			raw, err := json.Marshal(catalog)
			if err != nil {
				t.Fatal(err)
			}
			got, err := parseNativePRCatalog(raw, 42, catalog.HeadSHA, 2000)
			if test.want == "" && (err != nil || len(got.Candidates) != 2*len(nativePRTargets)) ||
				test.want != "" && (err == nil || err.Error() != test.want || got.Candidates != nil) {
				t.Fatalf("parsed catalog = %+v, %v, want %q", got, err, test.want)
			}
		})
	}
}

// Native pr_catalog/tests.rs
// a_catalog_needs_the_three_supported_targets_and_tolerates_an_older_intel_candidate
// (#7275): a catalog from before the Intel Mac drop still parses, and each
// supported target stays required.
func TestPRCatalogNeedsTheSupportedTargetsAndToleratesAnOlderIntelCandidate(t *testing.T) {
	parse := func(catalog nativePRCatalog) (nativePRCatalog, error) {
		t.Helper()
		raw, err := json.Marshal(catalog)
		if err != nil {
			t.Fatal(err)
		}
		return parseNativePRCatalog(raw, 42, catalog.HeadSHA, 2000)
	}
	older := fixturePRCatalogDocument()
	var candidates []nativePRCandidate
	for _, candidate := range older.Candidates {
		if candidate.Target == "x86_64-unknown-linux-musl" {
			intel := candidate
			intel.Target = release.RetiredTarget
			intel.Archive.Name = "tmt-" + intel.Product + "-" + release.RetiredTarget + ".tar.gz"
			intel.PayloadArtifact.ID += 500
			intel.PayloadArtifact.Name = fmt.Sprintf("tmt-pr-rc-payload-v2-pr42-%s-%s-9001-a2", intel.Product, release.RetiredTarget)
			candidates = append(candidates, intel)
		}
		candidates = append(candidates, candidate)
	}
	older.Candidates = candidates
	if got, err := parse(older); err != nil || len(got.Candidates) != 2*(len(nativePRTargets)+1) {
		t.Fatalf("older catalog with Intel = %+v, %v", got, err)
	}
	for _, target := range nativePRTargets {
		without := older
		without.Candidates = slices.DeleteFunc(slices.Clone(older.Candidates), func(candidate nativePRCandidate) bool {
			return candidate.Target == target
		})
		if _, err := parse(without); err == nil || err.Error() != "PR product verification does not cover all native targets." {
			t.Fatalf("catalog without %s = %v, want refused", target, err)
		}
	}
}

func TestSelectNativePRPayloadMetadataDoesNotDownloadPayload(t *testing.T) {
	const catalogZIPRoute = "actions/artifacts/8201/zip"
	catalog := fixturePRCatalogDocument()
	candidate := catalog.Candidates[len(nativePRTargets)-1]
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	archive := fixturePRCatalogZIP(t, "catalog.json", 0, 0644, raw, false)
	payloadRoute := fmt.Sprintf("actions/artifacts/%d", candidate.PayloadArtifact.ID)
	payload := fixturePRArtifact(candidate.PayloadArtifact.ID, catalog.Producer.RunID, candidate.PayloadArtifact.Name,
		candidate.PayloadArtifact.ZipBytes, candidate.PayloadArtifact.ZipSHA256)
	for _, test := range []struct {
		name, target, exact, wantedDigest, payload, want string
		epoch                                            nativePREligibility
		calls                                            int
	}{
		{"exact candidate", candidate.Target, candidate.Version, nativePRDigest(archive), payload, "", catalog.Eligibility, 2},
		{"wrong ZIP digest", candidate.Target, "", strings.Repeat("0", 64), payload, "Actions ZIP does not match authenticated artifact metadata.", catalog.Eligibility, 1},
		{"wrong target", "absent", "", nativePRDigest(archive), payload, "Current PR candidate does not contain this product and target.", catalog.Eligibility, 1},
		{"wrong exact version", candidate.Target, "1.2.3", nativePRDigest(archive), payload, "Current PR archive does not match the requested exact version.", catalog.Eligibility, 1},
		{"epoch changed", candidate.Target, "", nativePRDigest(archive), payload, "Catalog producer or eligibility epoch does not match current API evidence.", nativePREligibility{}, 1},
		{"payload metadata digest changed", candidate.Target, "", nativePRDigest(archive), strings.Replace(payload, candidate.PayloadArtifact.ZipSHA256, strings.Repeat("0", 64), 1), "Payload metadata does not match the selected catalog.", catalog.Eligibility, 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			meta := fixturePRArtifact(8201, catalog.Producer.RunID, "tmt-pr-rc-catalog-v2-pr42", uint64(len(archive)), test.wantedDigest)
			frozen := nativePRCatalogSelection{
				catalogID: 8201, metadata: []byte(meta),
				producer: nativePRRunIdentity{
					id: catalog.Producer.RunID, workflowID: catalog.Producer.WorkflowID, workflowPath: catalog.Producer.WorkflowPath,
					attempt: catalog.Producer.RunAttempt, toolingSHA: strings.Repeat("b", 40),
				},
			}
			calls := 0
			api := fixtureNativePRMetadataReader(func(_ context.Context, url, accept string, limit int) ([]byte, string, error) {
				calls++
				switch {
				case calls == 1 && url == nativePRAPIRoot+"/"+catalogZIPRoute && limit == nativePRCatalogZIPMax:
					if accept != "application/vnd.github+json" {
						t.Fatal("catalog ZIP Accept mismatch")
					}
					return archive, "", nil
				case calls == 2 && url == nativePRAPIRoot+"/"+payloadRoute && limit == nativePRMetadataLimit:
					return []byte(test.payload), "", nil
				default:
					t.Fatalf("unexpected acquisition request %q with limit %d", url, limit)
					return nil, "", nil
				}
			}, time.Now().Add(time.Minute))
			initial := nativePRInitialObservation{head: catalog.HeadSHA, epoch: test.epoch}
			got, err := selectNativePRPayloadMetadata(t.Context(), api, frozen, initial, 42, test.target, test.exact,
				func() (uint64, error) { return 2000, nil })
			if calls != test.calls || api.requests != test.calls-1 {
				t.Fatalf("GET count = %d (%d metadata), want %d", calls, api.requests, test.calls)
			}
			if test.want != "" {
				if err == nil || err.Error() != test.want || got.payloadMetadata != nil {
					t.Fatalf("selection = %+v, %v, want %q", got, err, test.want)
				}
				return
			}
			if err != nil || got.candidate.PayloadArtifact.ID != candidate.PayloadArtifact.ID ||
				got.catalogDigest != nativePRDigest(raw) || got.catalogZIPDigest != nativePRDigest(archive) ||
				string(got.payloadMetadata) != payload || got.payloadRoute != payloadRoute {
				t.Fatalf("payload metadata selection = %+v, %v", got, err)
			}
		})
	}
}

func fixtureNativePRPayloadZIP(t *testing.T, manifest, archive nativePRArchiveMember, manifestBytes, archiveBytes []byte) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	for _, file := range []struct {
		name string
		body []byte
	}{{manifest.Name, manifestBytes}, {archive.Name, archiveBytes}} {
		member, err := writer.Create(file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(file.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

func TestNativePRPayloadZIPRequiresDisjointExactMembers(t *testing.T) {
	a, b := []byte("manifest"), []byte("archive")
	manifest := nativePRArchiveMember{Name: "dist-manifest.json", Bytes: uint64(len(a)), SHA256: nativePRDigest(a)}
	archive := nativePRArchiveMember{Name: "tmt-cli-fixture.tar.gz", Bytes: uint64(len(b)), SHA256: nativePRDigest(b)}
	zipped := fixtureNativePRPayloadZIP(t, manifest, archive, a, b)
	got, err := readNativePRPayloadZIP(zipped, manifest, archive)
	if err != nil || !bytes.Equal(got.manifest, a) || !bytes.Equal(got.archive, b) {
		t.Fatalf("payload members = %+v, %v", got, err)
	}
	overlap := bytes.Clone(zipped)
	end := len(overlap) - 22
	central := int(binary.LittleEndian.Uint32(overlap[end+16:]))
	first := overlap[central:]
	second := first[46+int(binary.LittleEndian.Uint16(first[28:]))+
		int(binary.LittleEndian.Uint16(first[30:]))+int(binary.LittleEndian.Uint16(first[32:])):]
	copy(second[42:46], first[42:46])
	badDigest := archive
	badDigest.SHA256 = nativePRDigest(a)
	badSize := archive
	badSize.Bytes++
	badName := archive
	badName.Name = "../" + badName.Name
	for _, test := range []struct {
		name   string
		body   []byte
		member nativePRArchiveMember
	}{
		{"overlap", overlap, archive},
		{"size mismatch", zipped, badSize},
		{"digest mismatch", zipped, badDigest},
		{"non-root name", fixtureNativePRPayloadZIP(t, manifest, badName, a, b), archive},
		{"duplicate basename", fixtureNativePRPayloadZIP(t, manifest, manifest, a, b), archive},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got, err := readNativePRPayloadZIP(test.body, manifest, test.member); err == nil ||
				err.Error() != "Actions ZIP does not match its fixed member inventory." || got.manifest != nil || got.archive != nil {
				t.Fatalf("payload = %+v, %v", got, err)
			}
		})
	}
}

func TestNativePRAdmissionDownloadsOnlyForApplyAndRereadsOnce(t *testing.T) {
	payloadRoute := fmt.Sprintf("actions/artifacts/%d", fixturePRLinuxCLIPayload)
	const timelineRoute = "issues/234/timeline?per_page=100&page=1"
	const runRoute = "actions/runs/9001"
	const catalogRoute = "actions/artifacts/8201"
	const pullRoute = "pulls/234"
	zipRoute := payloadRoute + "/zip"
	base := fixturePRCatalogDocument()
	candidate := base.Candidates[len(nativePRTargets)-1]
	archiveBytes := []byte("private archive bytes")
	digest := nativePRDigest(archiveBytes)
	manifest, err := json.Marshal(map[string]any{
		"artifacts": map[string]any{candidate.Archive.Name: map[string]any{
			"kind": "executable-zip", "name": candidate.Archive.Name, "target_triples": []string{candidate.Target},
			"checksums": map[string]string{"sha256": digest},
		}},
		"releases": []any{map[string]any{
			"app_name": "tmt-cli", "app_version": candidate.Version, "artifacts": []string{candidate.Archive.Name},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	candidate.Archive.SHA256, candidate.Archive.Bytes = digest, uint64(len(archiveBytes))
	candidate.DistManifest.SHA256, candidate.DistManifest.Bytes = nativePRDigest(manifest), uint64(len(manifest))
	zipBytes := fixtureNativePRPayloadZIP(t, candidate.DistManifest, candidate.Archive, manifest, archiveBytes)
	pull, timeline := []byte(fixtureNativePRPull), []byte("["+fixtureNativePREnabled+"]")
	epoch, err := nativePREligibilityFromAPI(pull, timeline)
	if err != nil {
		t.Fatal(err)
	}
	initial := nativePRInitialObservation{head: strings.Repeat("a", 40), epoch: epoch, pull: pull, timeline: timeline}
	catalog := fixturePRArtifact(8201, 9001, fixturePRCatalogName, 19, digest)
	oldInventory := fixturePRInventory(catalog)
	oldRun := fixturePRRun(9001, nativePRWorkflowID)
	payloadMetadata := fixturePRArtifact(fixturePRLinuxCLIPayload, 9001, candidate.PayloadArtifact.Name, uint64(len(zipBytes)), nativePRDigest(zipBytes))
	frozen := nativePRCatalogSelection{inventoryRoute: fixturePRInventoryRoute, runRoute: runRoute, catalogRoute: catalogRoute,
		inventory: []byte(oldInventory), run: []byte(oldRun), metadata: []byte(catalog)}
	selected := nativePRPayloadSelection{candidate: candidate, payloadRoute: payloadRoute, payloadMetadata: []byte(payloadMetadata)}
	for _, test := range []struct {
		name, route, replacement, want string
		apply                          bool
		freshCalls                     int
	}{
		{name: "preview only", freshCalls: 6},
		{name: "apply before observation", apply: true, freshCalls: 6},
		{name: "head changed", route: pullRoute, replacement: strings.Replace(fixtureNativePRPull, initial.head, strings.Repeat("b", 40), 1),
			want: "PR head changed before admission.", freshCalls: 1},
		{name: "epoch changed", route: timelineRoute, replacement: "[" + strings.Replace(fixtureNativePREnabled, "6202", "6203", 1) + "]",
			want: "PR eligibility epoch changed before admission.", freshCalls: 2},
		{name: "inventory invalid", route: fixturePRInventoryRoute, replacement: `{"total_count":1,"artifacts":[]}`,
			want: "Named PR catalog inventory is incomplete or excessive.", freshCalls: 3},
		{name: "run changed", route: runRoute, replacement: strings.Replace(oldRun, `"run_attempt":2`, `"run_attempt":3`, 1),
			want: "PR candidate changed before its admission snapshot.", freshCalls: 6},
		{name: "catalog changed", route: catalogRoute, replacement: strings.Replace(catalog, "false", "true", 1),
			want: "PR candidate changed before its admission snapshot.", freshCalls: 6},
		{name: "payload metadata changed", route: payloadRoute, replacement: strings.Replace(payloadMetadata, "false", "true", 1),
			want: "PR candidate changed before its admission snapshot.", freshCalls: 6},
		{name: "payload ZIP digest before fresh reads", route: zipRoute, replacement: "corrupt", want: "Actions ZIP does not match authenticated artifact metadata.", apply: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			routes := []string{pullRoute, timelineRoute, fixturePRInventoryRoute, runRoute, catalogRoute, payloadRoute}
			if test.apply {
				routes = append([]string{zipRoute}, routes...)
			}
			responses := map[string][]byte{
				pullRoute: pull, timelineRoute: timeline, fixturePRInventoryRoute: []byte(oldInventory),
				runRoute: []byte(oldRun), catalogRoute: []byte(catalog), payloadRoute: []byte(payloadMetadata), zipRoute: zipBytes,
			}
			if test.route != "" {
				responses[test.route] = []byte(test.replacement)
			}
			calls := 0
			api := fixtureNativePRMetadataReader(func(_ context.Context, url, _ string, limit int) ([]byte, string, error) {
				if calls >= len(routes) || url != nativePRAPIRoot+"/"+routes[calls] {
					t.Fatalf("unexpected request %d: %s", calls, url)
				}
				route := routes[calls]
				calls++
				if route == zipRoute && limit != nativePRPayloadZIPMax {
					t.Fatalf("payload GET limit = %d", limit)
				}
				return responses[route], "", nil
			}, time.Now().Add(time.Minute))
			got, fresh, err := observeNativePRAdmission(t.Context(), api, 234, initial, frozen, selected, test.apply)
			expected := test.freshCalls
			if test.apply {
				expected++
			}
			if calls != expected || api.requests != test.freshCalls {
				t.Fatalf("calls %d, metadata %d, want %d and %d", calls, api.requests, expected, test.freshCalls)
			}
			if test.want != "" {
				if err == nil || err.Error() != test.want || got.manifest != nil || fresh.pull != nil {
					t.Fatalf("observation = %+v, %+v, %v, want %q", got, fresh, err, test.want)
				}
				return
			}
			if err != nil || !bytes.Equal(fresh.payload, []byte(payloadMetadata)) ||
				test.apply && (!bytes.Equal(got.manifest, manifest) || !bytes.Equal(got.archive, archiveBytes)) ||
				!test.apply && (got.manifest != nil || got.archive != nil) {
				t.Fatalf("observation = %+v, %+v, %v", got, fresh, err)
			}
		})
	}
}

func TestNativePRFingerprintUsesNativeTuple(t *testing.T) {
	e := nativePRActionsEvidence{HeadSHA: "<fixture>", Producer: nativePRProducer{RunID: 9007199254740993}}
	const nativeWire = `["<fixture>",{"workflow_id":0,"workflow_path":"","workflow_sha256":"","tooling_sha":"","run_id":9007199254740993,"run_attempt":0},{"label":"","label_id":0,"enabled_event_id":0,"enabled_at_ms":0},{"product":"","target":"","version":"","application_schema":{"schema_version":0,"product":"","source_sha":"","databases":[],"source_files":[]},"payload_artifact":{"id":0,"name":"","zip_sha256":"","zip_bytes":0},"dist_manifest":{"name":"","sha256":"","bytes":0},"archive":{"name":"","sha256":"","bytes":0},"verification":{"prepare_run_id":0,"prepare_run_attempt":0,"prepare_tooling_sha":"","source_sha":"","complete":false}}]`
	want := nativePRDigest([]byte(nativeWire))
	check := func(what string, equal bool) {
		t.Helper()
		got, err := e.fingerprint()
		if err != nil || (got == want) != equal {
			t.Fatalf("%s fingerprint = %s, %v, want equal to the native tuple: %t", what, got, err, equal)
		}
	}
	check("original", true)
	e.Admission.ObservedAtMS, e.Admission.PullSHA256 = 1000, strings.Repeat("c", 64)
	check("admission observation changed", true)
	e.Producer.RunID++
	check("producer changed", false)
	e.Producer.RunID--
	e.Candidate.Version = "1.2.3"
	check("candidate changed", false)
}

func TestResolveNativePRAdmissionCapturesOrderedSchemaEvidence(t *testing.T) {
	catalog := fixturePRCatalogDocument()
	const pr = 42
	pull := []byte(strings.Replace(fixtureNativePRPull, "234", "42", 1))
	timeline := []byte("[" + fixtureNativePREnabled + "]")
	epoch, err := nativePREligibilityFromAPI(pull, timeline)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Eligibility = epoch
	catalog.PublishedAtMS, catalog.ExpiresAtMS = epoch.EnabledAtMS, epoch.EnabledAtMS+60000
	initial := nativePRInitialObservation{head: catalog.HeadSHA, epoch: epoch, pull: pull, timeline: timeline}
	const inventoryRoute = "actions/artifacts?name=tmt-pr-rc-catalog-v2-pr42&per_page=100&page=1"
	const runRoute = "actions/runs/9001"
	const catalogRoute = "actions/artifacts/8201"
	payloadRoute := fmt.Sprintf("actions/artifacts/%d", fixturePRLinuxCLIPayload)
	zipRoute := payloadRoute + "/zip"
	digest := strings.Repeat("c", 64)
	artifact := fixturePRArtifact(8201, 9001, "tmt-pr-rc-catalog-v2-pr42", 19, digest)
	frozen := nativePRCatalogSelection{catalogID: 8201, inventoryRoute: inventoryRoute, runRoute: runRoute, catalogRoute: catalogRoute,
		inventory: []byte(fixturePRInventory(artifact)), run: []byte(fixturePRRun(9001, nativePRWorkflowID)), metadata: []byte(artifact)}
	archiveBytes := []byte("private PR payload")
	for _, test := range []struct {
		name, want                                          string
		apply, optIn, drift, badAlphaSHA, badManifestSchema bool
		local, alpha                                        uint32
	}{
		{name: "preview", local: 101, alpha: 101},
		{name: "apply", apply: true, local: 101, alpha: 101},
		{name: "fresh drift before alpha", drift: true, want: "PR candidate changed before its admission snapshot.", local: 101, alpha: 101},
		{name: "alpha source drift before local", badAlphaSHA: true, want: "Invalid PR application-schema evidence.", local: 101, alpha: 101},
		{name: "schema ahead needs consent", local: 101, alpha: 100, want: "The candidate schema is ahead of the latest alpha; explicit schema-ahead consent is required."},
		{name: "schema ahead accepted", local: 101, alpha: 100, optIn: true},
		{name: "future local refuses even with consent", local: 102, alpha: 100, optIn: true,
			want: "The selected application schema is older than local data; wait for a compatible release."},
		{name: "apply manifest provenance", apply: true, local: 101, alpha: 101, badManifestSchema: true,
			want: "PR manifest application-schema evidence does not match its provenance."},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := catalog.Candidates[len(nativePRTargets)-1]
			schema := candidate.ApplicationSchema
			if test.badManifestSchema {
				schema.SourceSHA = strings.Repeat("e", 40)
			}
			candidate.Archive.Bytes, candidate.Archive.SHA256 = uint64(len(archiveBytes)), nativePRDigest(archiveBytes)
			manifest := fixturePRAdmissionManifest(t, candidate, candidate.Version, schema)
			candidate.DistManifest.Bytes, candidate.DistManifest.SHA256 = uint64(len(manifest)), nativePRDigest(manifest)
			zipped := fixtureNativePRPayloadZIP(t, candidate.DistManifest, candidate.Archive, manifest, archiveBytes)
			candidate.PayloadArtifact.ZipBytes, candidate.PayloadArtifact.ZipSHA256 = uint64(len(zipped)), nativePRDigest(zipped)
			payload := fixturePRArtifact(fixturePRLinuxCLIPayload, 9001, candidate.PayloadArtifact.Name, uint64(len(zipped)), nativePRDigest(zipped))
			selected := nativePRPayloadSelection{
				catalog: catalog, candidate: candidate, payloadRoute: payloadRoute, payloadMetadata: []byte(payload),
				catalogZIPDigest: digest, catalogDigest: digest,
			}
			pullRoute, timelineRoute := "pulls/42", "issues/42/timeline?per_page=100&page=1"
			routes := []string{pullRoute, timelineRoute, inventoryRoute, runRoute, catalogRoute, payloadRoute}
			if test.apply {
				routes = append([]string{zipRoute}, routes...)
			}
			freshPull := append(bytes.Clone(pull), ' ')
			bodies := map[string][]byte{
				pullRoute: freshPull, timelineRoute: timeline, inventoryRoute: frozen.inventory, runRoute: frozen.run,
				catalogRoute: frozen.metadata, payloadRoute: selected.payloadMetadata, zipRoute: zipped,
			}
			if test.drift {
				bodies[payloadRoute] = []byte(strings.Replace(payload, "false", "true", 1))
			}
			var sequence []string
			api := fixtureNativePRMetadataReader(func(_ context.Context, url, _ string, _ int) ([]byte, string, error) {
				i := len(sequence)
				if i >= len(routes) || url != nativePRAPIRoot+"/"+routes[i] {
					t.Fatalf("unexpected observation %q", url)
				}
				sequence = append(sequence, routes[i])
				return bodies[routes[i]], "", nil
			}, time.Now().Add(time.Minute))
			alphaSchema := candidate.ApplicationSchema
			alphaSchema.SourceSHA = strings.Repeat("d", 40)
			alphaSchema.Databases = []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: test.alpha}}
			alphaManifest := fixturePRAdmissionManifest(t, candidate, "1.2.3-alpha", alphaSchema)
			sources := nativePRAdmissionSources{
				alpha: func(_ context.Context, target string) (release.NativeAlphaManifest, error) {
					if len(sequence) != len(routes) || target != candidate.Target || test.drift {
						t.Fatal("alpha observation preceded fresh evidence")
					}
					sequence = append(sequence, "alpha")
					sourceSHA := alphaSchema.SourceSHA
					if test.badAlphaSHA {
						sourceSHA = catalog.HeadSHA
					}
					return release.NativeAlphaManifest{ReleaseID: 71, Version: "1.2.3-alpha", SourceSHA: sourceSHA,
						ManifestSHA256: nativePRDigest(alphaManifest), Bytes: alphaManifest}, nil
				},
				local: func(context.Context) ([]nativePRDatabaseSchema, error) {
					if sequence[len(sequence)-1] != "alpha" || test.badAlphaSHA {
						t.Fatal("local read preceded verified alpha")
					}
					sequence = append(sequence, "local")
					return []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: test.local}}, nil
				},
				now: func() (uint64, error) {
					if sequence[len(sequence)-1] != "local" {
						t.Fatal("observation time preceded local read")
					}
					sequence = append(sequence, "clock")
					return catalog.PublishedAtMS + 1000, nil
				},
			}
			got, err := resolveNativePRAdmission(t.Context(), api, pr, initial, frozen, selected, test.apply, test.optIn, sources)
			if test.want != "" {
				if err == nil || err.Error() != test.want || got.fingerprint != "" || got.payload.archive != nil {
					t.Fatalf("admission = %+v, %v, want %q", got, err, test.want)
				}
				return
			}
			provenance := got.provenance
			if err != nil || sequence[len(sequence)-1] != "clock" || got.fingerprint == "" ||
				provenance.Admission.PullSHA256 != nativePRDigest(freshPull) || provenance.Admission.InitialPullSHA256 != nativePRDigest(pull) ||
				provenance.Admission.LocalSchemas[0].Version != test.local || provenance.Admission.SchemaAheadOptIn != test.optIn ||
				test.apply && !bytes.Equal(got.payload.archive, archiveBytes) || !test.apply && got.payload.archive != nil {
				t.Fatalf("admission = %+v, %v", got, err)
			}
		})
	}
}

func fixturePRAdmissionManifest(t *testing.T, candidate nativePRCandidate, version string, schema nativePRApplicationSchema) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"artifacts": map[string]any{candidate.Archive.Name: map[string]any{
			"kind": "executable-zip", "name": candidate.Archive.Name, "target_triples": []string{candidate.Target},
			"checksums": map[string]string{"sha256": candidate.Archive.SHA256},
		}},
		"releases": []any{map[string]any{
			"app_name": "tmt-cli", "app_version": version, "artifacts": []string{candidate.Archive.Name},
		}},
		"tmt_application_schema": schema,
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

type nativePRFixtureTransport func(*http.Request) (*http.Response, error)

func (transport nativePRFixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestResolveNativePRComposesCredentialAndSchemaBoundary(t *testing.T) {
	const token = "synthetic-PR-credential"
	const second = "synthetic-secondary"
	const pullRoute = "pulls/42"
	const timelineRoute = "issues/42/timeline?per_page=100&page=1"
	const inventoryRoute = "actions/artifacts?name=tmt-pr-rc-catalog-v2-pr42&per_page=100&page=1"
	const runRoute = "actions/runs/9001"
	const catalogRoute = "actions/artifacts/8201"
	payloadRoute := fmt.Sprintf("actions/artifacts/%d", fixturePRLinuxCLIPayload)
	const catalogBlob = "https://fixture.blob.core.windows.net/container/catalog.zip?signature=synthetic"
	const payloadBlob = "https://fixture.blob.core.windows.net/container/payload.zip?signature=synthetic"
	catalog := fixturePRCatalogDocument()
	pull := []byte(strings.Replace(fixtureNativePRPull, "234", "42", 1))
	timeline := []byte("[" + fixtureNativePREnabled + "]")
	epoch, err := nativePREligibilityFromAPI(pull, timeline)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Eligibility = epoch
	catalog.PublishedAtMS, catalog.ExpiresAtMS = epoch.EnabledAtMS, epoch.EnabledAtMS+60000
	candidate := &catalog.Candidates[len(nativePRTargets)-1]
	archive := []byte("synthetic archive")
	candidate.Archive.Bytes, candidate.Archive.SHA256 = uint64(len(archive)), nativePRDigest(archive)
	candidate.ApplicationSchema.Databases = []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: uint32(storage.SchemaVersion)}}
	// A product's candidates share one verified application schema.
	for i := range catalog.Candidates {
		if catalog.Candidates[i].Product == candidate.Product {
			catalog.Candidates[i].ApplicationSchema = candidate.ApplicationSchema
		}
	}
	manifest := fixturePRAdmissionManifest(t, *candidate, candidate.Version, candidate.ApplicationSchema)
	candidate.DistManifest.Bytes, candidate.DistManifest.SHA256 = uint64(len(manifest)), nativePRDigest(manifest)
	payloadZIP := fixtureNativePRPayloadZIP(t, candidate.DistManifest, candidate.Archive, manifest, archive)
	candidate.PayloadArtifact.ZipBytes, candidate.PayloadArtifact.ZipSHA256 = uint64(len(payloadZIP)), nativePRDigest(payloadZIP)
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	catalogZIP := fixturePRCatalogZIP(t, "catalog.json", 0, 0644, raw, false)
	catalogMetadata := fixturePRArtifact(8201, 9001, "tmt-pr-rc-catalog-v2-pr42", uint64(len(catalogZIP)), nativePRDigest(catalogZIP))
	payloadMetadata := fixturePRArtifact(candidate.PayloadArtifact.ID, 9001, candidate.PayloadArtifact.Name,
		uint64(len(payloadZIP)), nativePRDigest(payloadZIP))
	alphaURLs, alphaBodies := fixtureNativePRAlphaRoutes(t, *candidate)
	knownBodies := map[string][]byte{
		pullRoute: pull, timelineRoute: timeline, inventoryRoute: []byte(fixturePRInventory(catalogMetadata)),
		runRoute: []byte(fixturePRRun(9001, nativePRWorkflowID)), catalogRoute: []byte(catalogMetadata),
		payloadRoute: []byte(payloadMetadata), fixturePRWorkflowRoute: []byte(`{"id":380603134,"path":".github/workflows/pr-rc.yml"}`),
	}
	public := map[string][]byte{catalogBlob: catalogZIP, payloadBlob: payloadZIP}
	for i, rawURL := range alphaURLs {
		public[rawURL] = alphaBodies[i]
	}

	lookup := home.Env(func(key string) (string, bool) {
		switch key {
		case "GH_TOKEN":
			return token, true
		case "GITHUB_TOKEN":
			return second, true
		default:
			t.Fatal("unexpected credential key")
			return "", false
		}
	})
	world := t.TempDir()
	missingDir := filepath.Join(world, "missing")
	missing := home.Root{Dir: missingDir, Database: filepath.Join(missingDir, home.DatabaseName)}
	current := storagetest.Seed(t, filepath.Join(world, "current"))
	for _, test := range []struct {
		name, want                                string
		apply, missing, transportError, paginated bool
	}{
		{name: "preview"},
		{name: "apply", apply: true},
		{name: "missing private schema", missing: true, want: errUnknownNativePRSchema.Error()},
		{name: "redacted transport error", transportError: true, want: "HTTPS release request failed"},
		{name: "incomplete metadata", paginated: true, want: "PR candidate metadata inventory is incomplete."},
	} {
		t.Run(test.name, func(t *testing.T) {
			apiURL := func(route string) string { return nativePRAPIRoot + "/" + route }
			catalogZIPURL, payloadZIPURL := apiURL(catalogRoute+"/zip"), apiURL(payloadRoute+"/zip")
			routes := []string{apiURL(pullRoute), apiURL(timelineRoute), apiURL(inventoryRoute), apiURL(runRoute),
				apiURL(fixturePRWorkflowRoute), apiURL(catalogRoute), catalogZIPURL, catalogBlob, apiURL(payloadRoute)}
			if test.apply {
				routes = append(routes, payloadZIPURL, payloadBlob)
			}
			routes = append(routes, apiURL(pullRoute), apiURL(timelineRoute), apiURL(inventoryRoute), apiURL(runRoute), apiURL(catalogRoute), apiURL(payloadRoute))
			routes = append(routes, alphaURLs...)
			if test.transportError || test.paginated {
				routes = routes[:1]
			}
			calls := 0
			client := &http.Client{Transport: nativePRFixtureTransport(func(request *http.Request) (*http.Response, error) {
				raw := request.URL.String()
				if calls >= len(routes) || raw != routes[calls] || request.Method != http.MethodGet {
					t.Fatalf("unexpected synthetic request at %d: %s", calls, raw)
				}
				calls++
				route, isAPI := strings.CutPrefix(raw, nativePRAPIRoot+"/")
				wantAuth := ""
				if isAPI {
					wantAuth = "Bearer " + token
				}
				if request.Header.Get("Authorization") != wantAuth {
					t.Fatal("credential escaped its API hop or used the wrong source")
				}
				if test.transportError {
					return nil, errors.New("private failure " + token)
				}
				header := make(http.Header)
				if test.paginated {
					header.Set("Link", "<https://fixture.invalid/page>; rel=next")
				}
				body := public[raw]
				status := http.StatusOK
				switch raw {
				case catalogZIPURL:
					status = http.StatusFound
					header.Set("Location", catalogBlob)
				case payloadZIPURL:
					status = http.StatusFound
					header.Set("Location", payloadBlob)
				default:
					if isAPI {
						body = knownBodies[route]
					}
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}, nil
			})}
			root := current
			if test.missing {
				root = missing
			}
			before := snapshotNativeInspection(t, world)
			got, err := resolveNativePR(t.Context(), nativePRResolveRequest{
				root: root, pr: 42, target: candidate.Target, exact: candidate.Version, apply: test.apply, deadline: time.Now().Add(time.Minute),
			}, client, lookup, func() (uint64, error) { return catalog.PublishedAtMS + 1000, nil })
			if calls != len(routes) {
				t.Fatalf("observed %d of %d expected requests, error: %v", calls, len(routes), err)
			}
			if !maps.Equal(before, snapshotNativeInspection(t, world)) {
				t.Fatal("schema observation changed private bytes or namespace")
			}
			if test.want != "" {
				if err == nil || err.Error() != test.want || got.fingerprint != "" || got.payload.archive != nil {
					t.Fatalf("expected redacted refusal %q", test.want)
				}
				return
			}
			if err != nil || got.fingerprint == "" ||
				!slices.Equal(got.provenance.Admission.LocalSchemas, candidate.ApplicationSchema.Databases) ||
				test.apply && !bytes.Equal(got.payload.archive, archive) || !test.apply && got.payload.archive != nil {
				t.Fatalf("unexpected resolver result, error: %v", err)
			}
			wire, err := json.Marshal(got.provenance)
			if err != nil || bytes.Contains(wire, []byte(token)) || bytes.Contains(wire, []byte(second)) {
				t.Fatal("credential leaked into resolver evidence")
			}
		})
	}

	for _, primary := range []string{"", token + "\n"} {
		t.Run(fmt.Sprintf("credential refusal length %d", len(primary)), func(t *testing.T) {
			client := &http.Client{Transport: nativePRFixtureTransport(func(*http.Request) (*http.Response, error) {
				t.Fatal("credential refusal performed HTTP")
				return nil, nil
			})}
			request := nativePRResolveRequest{root: missing, pr: 42, target: candidate.Target, deadline: time.Now().Add(time.Minute)}
			before := snapshotNativeInspection(t, world)
			got, err := resolveNativePR(t.Context(), request, client, func(key string) (string, bool) {
				if key == "GH_TOKEN" {
					return primary, primary != ""
				}
				return second, primary != ""
			}, func() (uint64, error) {
				t.Fatal("credential refusal reached admission clock")
				return 0, nil
			})
			if err == nil || !strings.HasPrefix(err.Error(), "PR channels require GitHub Actions read authentication:") ||
				strings.Contains(err.Error(), token) || got.fingerprint != "" || !maps.Equal(before, snapshotNativeInspection(t, world)) {
				t.Fatal("expected redacted credential refusal with the private namespace unchanged")
			}
		})
	}
	env := []string{"PATH=/private/bin", "GH_TOKEN=" + token, "TMT_HOME=/private/core", "GITHUB_TOKEN=" + second}
	if !slices.Equal(nativeHandoffEnv(env), []string{env[0], env[2]}) || env[1] != "GH_TOKEN="+token || env[3] != "GITHUB_TOKEN="+second {
		t.Fatal("child credential stripping did not preserve the invocation environment")
	}
}

func fixtureNativePRAlphaRoutes(t *testing.T, candidate nativePRCandidate) ([]string, [][]byte) {
	t.Helper()
	const index = "https://raw.githubusercontent.com/tmt-ninja/tmt/release-index/"
	const releaseURL = "https://github.com/tmt-ninja/tmt/releases/download/v1.2.3-alpha.8/"
	const tag = "v1.2.3-alpha.8"
	const version = "1.2.3-alpha.8"
	schema := candidate.ApplicationSchema
	schema.SourceSHA = strings.Repeat("d", 40)
	manifest := fixturePRAdmissionManifest(t, candidate, version, schema)
	asset := func(name, url string, body []byte) map[string]any {
		return map[string]any{"name": name, "url": url, "size": len(body), "sha256": nativePRDigest(body)}
	}
	marshal := func(value map[string]any) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	archives := map[string]any{}
	for _, target := range nativePRTargets {
		name := "tmt-cli-" + target + ".tar.gz"
		archives[target] = asset(name, releaseURL+name, []byte("unused alpha archive"))
	}
	record := marshal(map[string]any{
		"schemaVersion": 1, "product": "cli", "tag": tag, "version": version, "releaseId": 71,
		"sourceSha": schema.SourceSHA, "manifest": asset("dist-manifest.json", releaseURL+"dist-manifest.json", manifest), "archives": archives,
	})
	recordURL := index + "records/" + tag + ".json"
	pointer := marshal(map[string]any{
		"schemaVersion": 1, "product": "cli", "tag": tag, "version": version, "channel": "alpha",
		"record": asset("tmt-release-record.json", recordURL, record),
	})
	return []string{index + "channels/cli/alpha.json", recordURL, releaseURL + "dist-manifest.json"}, [][]byte{pointer, record, manifest}
}
