package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

const importSource = "11111111-1111-4111-8111-111111111111"
const importRoom = "22222222-2222-4222-8222-222222222222"

func jobImportFixture(t *testing.T) (file, digest, message string) {
	t.Helper()
	file = filepath.Join(t.TempDir(), "legacy.json")
	message = "  雪\x00\r\n" + strings.Repeat("é", 20_000)
	data, err := json.Marshal(map[string]any{
		"version":  2,
		"counters": map[string]uint64{importRoom: 12, "44444444-4444-4444-8444-444444444444": 0},
		"jobs": []map[string]any{{
			"id": "c11", "roomId": importRoom, "ownerId": nil, "message": message, "revision": 7,
			"state": "no owner", "pause": map[string]any{"by": "legacy pause", "atMs": 1800000},
			"schedule": map[string]any{"kind": "every", "zone": "UTC", "seconds": 600, "anchorMs": 0},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	input := binary.BigEndian.AppendUint64([]byte("tmt:orchestration:legacy-jobs:v1\x00"), uint64(len(data)))
	sum := sha256.Sum256(append(input, data...))
	return file, hex.EncodeToString(sum[:]), message
}

func jobImportCall(t *testing.T, status int, args ...string) map[string]any {
	t.Helper()
	var out, stderr bytes.Buffer
	args = append(args, "--json")
	result := Main(args, &out, &stderr)
	var decoded map[string]any
	if result != status || stderr.Len() != 0 || json.Unmarshal(out.Bytes(), &decoded) != nil {
		t.Fatalf("orch import %q exit=%d stdout=%q stderr=%q", args, result, &out, &stderr)
	}
	return decoded
}

func TestJobImportPreviewIsReadOnlyAndRefusesLinkedSource(t *testing.T) {
	root := filepath.Join(t.TempDir(), "absent")
	t.Setenv(flavor.EnvHome, root)
	file, digest, _ := jobImportFixture(t)
	preview := jobImportCall(t, 0, "orch", "job", "import", "--file", file, "--source-id", importSource, "--digest", digest)
	if preview["sourceId"] != importSource || preview["sourceDigest"] != digest ||
		preview["requiresConsent"] != true || preview["jobs"] != float64(1) {
		t.Fatalf("import preview = %+v", preview)
	}
	link := filepath.Join(filepath.Dir(file), "linked.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	refused := jobImportCall(t, 1, "orch", "job", "import", "--file", link, "--source-id", importSource, "--digest", digest, "--yes")
	if refused["error"].(map[string]any)["code"] != "ORCH_INPUT_INVALID" {
		t.Fatalf("linked source = %+v", refused)
	}
	oversize := filepath.Join(filepath.Dir(file), "oversize.json")
	f, err := os.Create(oversize)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(16*1024*1024 + 1); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	refused = jobImportCall(t, 1, "orch", "job", "import", "--file", oversize, "--source-id", importSource, "--digest", digest, "--yes")
	if refused["error"].(map[string]any)["code"] != "ORCH_INPUT_INVALID" {
		t.Fatalf("oversized source = %+v", refused)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("preview or refusal opened storage: %v", err)
	}
}

// Maps the native frozen-file lifecycle and immutable-receipt assertions.
func TestJobImportRecoversExactReceiptAndDoesNotReplay(t *testing.T) {
	root := filepath.Join(t.TempDir(), "store")
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("TZ", "UTC")
	file, digest, message := jobImportFixture(t)
	absent := jobImportCall(t, 3, "orch", "job", "import-receipt", importSource)
	if absent["error"].(map[string]any)["code"] != "ORCH_JOB_IMPORT_NOT_FOUND" {
		t.Fatalf("missing receipt = %+v", absent)
	}
	args := []string{"orch", "job", "import", "--file", file, "--source-id", importSource, "--digest", digest, "--yes"}
	accepted := jobImportCall(t, 0, args...)
	replayed := jobImportCall(t, 0, args...)
	recovered := jobImportCall(t, 0, "orch", "job", "import-receipt", importSource)
	receipt := accepted["receipt"].(map[string]any)
	if accepted["requiresConsent"] != false || !reflect.DeepEqual(accepted, replayed) ||
		!reflect.DeepEqual(receipt, recovered["receipt"]) || recovered["requiresConsent"] != nil {
		t.Fatalf("receipts differ: accepted=%+v replayed=%+v recovered=%+v", accepted, replayed, recovered)
	}
	reference := receipt["jobs"].([]any)[0].(map[string]any)
	if reference["displayId"] != "j1" || reference["cronId"] != float64(11) || reference["roomId"] != importRoom ||
		len(receipt["counters"].(map[string]any)) != 2 {
		t.Fatalf("legacy receipt = %+v", receipt)
	}
	shown := jobImportCall(t, 0, "orch", "job", "show", "j1")["job"].(map[string]any)
	if shown["revision"] != float64(7) || shown["definition"].(map[string]any)["message"] != message ||
		shown["manualPause"].(map[string]any)["by"] != "legacy pause" {
		t.Fatal("adoption changed the exact message, revision or pause")
	}
	conflict := jobImportCall(t, 5, "orch", "job", "import", "--file", file, "--source-id",
		"33333333-3333-4333-8333-333333333333", "--digest", digest, "--yes")
	if conflict["error"].(map[string]any)["code"] != "ORCH_CONFLICT" ||
		len(jobImportCall(t, 0, "orch", "job", "ls")["jobs"].([]any)) != 1 {
		t.Fatalf("new source modified adopted inventory: %+v", conflict)
	}
}
