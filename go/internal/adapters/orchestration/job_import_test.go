package orchestration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const frozenJobImport = `{
  "version": 2,
  "counters": {
    "22222222-2222-4222-8222-222222222222": 8,
    "33333333-3333-4333-8333-333333333333": 0
  },
  "jobs": [
    {
      "id": "c5",
      "roomId": "22222222-2222-4222-8222-222222222222",
      "ownerId": null,
      "message": "  adopt 雪\u0000\r\n",
      "schedule": {
        "kind": "every",
        "zone": "UTC",
        "seconds": 300,
        "anchorMs": 0
      },
      "revision": 7,
      "state": "no owner",
      "pause": {
        "by": "retired proof",
        "atMs": 1795914200000
      }
    }
  ]
}
`

func TestJobImportPreflightMatchesTheNativeFrozenSource(t *testing.T) {
	const source = "11111111-1111-4111-8111-111111111111"
	const digest = "55ea229452a10eb2fc8b74d66c790a5074770fe1d3ec37136cc259bad7a38359"
	root := t.TempDir()
	file := filepath.Join(root, "frozen.json")
	if err := os.WriteFile(file, []byte(frozenJobImport), 0600); err != nil {
		t.Fatal(err)
	}
	plan, failure := ReadJobImportFile(file, source, digest)
	if failure != nil || plan.SourceID != source || plan.SourceDigest != digest || len(plan.Jobs) != 1 {
		t.Fatalf("preflight = %+v, failure = %+v", plan, failure)
	}
	job := plan.Jobs[0]
	room := core.RoomID("22222222-2222-4222-8222-222222222222")
	if job.Definition.RoomID == nil || *job.Definition.RoomID != room || job.Revision != 7 || job.CronID != 5 ||
		job.Definition.Message != "  adopt 雪\x00\r\n" || job.Definition.Pause == nil || job.Definition.Pause.By != "retired proof" ||
		plan.Counters[room] != 8 || len(plan.Counters) != 2 {
		t.Fatalf("frozen source projection = %+v, job = %+v", plan, job)
	}
	link := filepath.Join(root, "link.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	if _, failure := ReadJobImportFile(link, source, digest); failure == nil || failure.Code != "ORCH_INPUT_INVALID" {
		t.Fatalf("symlink preflight = %+v", failure)
	}
	if err := os.WriteFile(file, []byte(frozenJobImport+" "), 0600); err != nil {
		t.Fatal(err)
	}
	if _, failure := ReadJobImportFile(file, source, digest); failure == nil || failure.Code != "ORCH_CONFLICT" {
		t.Fatalf("byte-distinct source = %+v", failure)
	}
}

func TestJobImportRefusesInvalidFrozenMetadata(t *testing.T) {
	for _, data := range []string{
		strings.Replace(frozenJobImport, `"state": "no owner"`, `"state": "on"`, 1),
		strings.Replace(frozenJobImport, `"revision": 7`, `"revision": 0`, 1),
		strings.Replace(frozenJobImport, `222222222222": 8`, `222222222222": 4`, 1),
		strings.Replace(frozenJobImport, `333333333333": 0`, `333333333333": null`, 1),
	} {
		if _, failure := decodeJobImport([]byte(data)); failure == nil || failure.Code != "ORCH_INPUT_INVALID" {
			t.Fatalf("invalid frozen metadata admitted: %+v", failure)
		}
	}
}
