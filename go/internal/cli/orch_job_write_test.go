package cli

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestJobWriteConsentReadsOneBoundedAnswer(t *testing.T) {
	for _, example := range []struct {
		name, line string
		accept     bool
	}{
		{"confirmed", "yEs\n", true},
		{"default decline", "\n", false},
		{"lookalike decline", "yeſ\n", false},
		{"overlong declined and drained", "yes" + strings.Repeat(" ", 257) + "\n", false},
		{"newline fits at the bound", "yes" + strings.Repeat(" ", 252) + "\n", true},
	} {
		t.Run(example.name, func(t *testing.T) {
			reader := strings.NewReader(example.line + "next\n")
			accepted, err := readOrchWriteAnswer(reader)
			if accepted != example.accept || err != nil || reader.Len() != len("next\n") {
				t.Fatalf("consent = %v, remaining = %d, error = %v", accepted, reader.Len(), err)
			}
		})
	}
}

// Maps the native jobs fixture's preview-only, exact-message, pause, reassign
// and nonreused display-number assertions through the public CLI.
func TestJobWriteCLIRequiresConsentAndPreservesJobLifecycle(t *testing.T) {
	root := t.TempDir()
	t.Setenv(flavor.EnvHome, root)
	t.Setenv("TZ", "UTC")
	cli := systemApplication()
	run := func(status int, args ...string) map[string]any {
		t.Helper()
		var stdout, stderr bytes.Buffer
		if len(args) > 2 && args[0] == "orch" && args[1] == "job" && args[2] != "ls" && args[2] != "show" {
			args = append(args, "--identity", "Ben")
		}
		args = append(args, "--json")
		actual := cli.run(t.Context(), args, &stdout, &stderr)
		var view map[string]any
		if actual != status || stderr.Len() != 0 || json.Unmarshal(stdout.Bytes(), &view) != nil {
			t.Fatalf("%v: exit=%d stdout=%q stderr=%q", args, actual, &stdout, &stderr)
		}
		return view
	}
	const message = "  standup\x00雪\r\n"
	run(0, "identity", "create", "Ben")
	storagetest.RecordUser(t, root, "Ben")
	owner := run(0, "identity", "create", "Worker")["identity"].(map[string]any)["id"]
	other := run(0, "identity", "create", "Day-1")["identity"].(map[string]any)["id"]
	db, err := sql.Open("sqlite", filepath.Join(root, home.DatabaseName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cursor := func() uint64 {
		t.Helper()
		var revision uint64
		if err := db.QueryRowContext(t.Context(), "SELECT value FROM change_cursor WHERE id=1").Scan(&revision); err != nil {
			t.Fatal(err)
		}
		return revision
	}
	before := cursor()
	candidate := map[string]any{
		"message":  message,
		"schedule": map[string]any{"kind": "every", "zone": "UTC", "seconds": 60, "anchorMs": 0},
	}
	file := filepath.Join(root, "job.json")
	writeCandidate := func() {
		t.Helper()
		data, err := json.Marshal(candidate)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeCandidate()
	link := filepath.Join(root, "job-link.json")
	if err := os.Symlink(file, link); err != nil {
		t.Fatal(err)
	}
	rejected := run(1, "orch", "job", "add", "--file", link)
	if rejected["error"].(map[string]any)["message"] != "Could not read the job file. Check that it exists, is a plain file and is not too large." {
		t.Fatalf("symlink admission = %+v", rejected)
	}
	preview := run(0, "orch", "job", "add", "--file", file)
	if preview["requiresConsent"] != true || preview["before"] != nil || preview["after"].(map[string]any)["message"] != message ||
		len(run(0, "orch", "job", "ls")["jobs"].([]any)) != 0 || cursor() != before {
		t.Fatalf("preview must neither allocate nor change text: %+v", preview)
	}

	added := run(0, "orch", "job", "add", "--file", file, "--yes")
	job := added["job"].(map[string]any)
	if added["changed"] != true || job["displayId"] != "j1" || job["manualPause"].(map[string]any)["by"] != "no owner" ||
		job["definition"].(map[string]any)["message"] != message {
		t.Fatalf("created job = %+v", added)
	}
	rejected = run(1, "orch", "job", "resume", "j1", "--yes")
	if rejected["error"].(map[string]any)["code"] != "ORCH_JOB_NO_OWNER" {
		t.Fatalf("unowned resume = %+v", rejected)
	}
	reassigned := run(0, "orch", "job", "reassign", "j1", "Worker", "--yes")
	job = reassigned["job"].(map[string]any)
	if job["definition"].(map[string]any)["ownerIdentityId"] != owner ||
		job["manualPause"].(map[string]any)["by"] != "no owner" {
		t.Fatalf("reassignment cleared pause or changed owner: %+v", reassigned)
	}
	noOp := run(0, "orch", "job", "pause", "j1", "--yes")
	if noOp["changed"] != false || noOp["configurationRevision"] != reassigned["configurationRevision"] ||
		noOp["job"].(map[string]any)["revision"] != job["revision"] {
		t.Fatalf("second pause changed the revision or attribution: %+v", noOp)
	}
	resumed := run(0, "orch", "job", "resume", "j1", "--yes")
	if resumed["changed"] != true || resumed["job"].(map[string]any)["manualPause"] != nil {
		t.Fatalf("resume = %+v", resumed)
	}
	paused := run(0, "orch", "job", "pause", "j1", "--yes")["job"].(map[string]any)["manualPause"].(map[string]any)
	moved := run(0, "orch", "job", "reassign", "j1", "Day-1", "--yes")["job"].(map[string]any)
	movedPause := moved["manualPause"].(map[string]any)
	if paused["by"] != "manual" || movedPause["by"] != "manual" || movedPause["atMs"] != paused["atMs"] ||
		moved["definition"].(map[string]any)["ownerIdentityId"] != other {
		t.Fatalf("reassignment lost native manual pause: %+v", moved)
	}
	candidate["ownerIdentityId"], candidate["message"] = other, message+" updated "
	writeCandidate()
	edited := run(0, "orch", "job", "edit", "j1", "--file", file, "--yes")
	if edited["job"].(map[string]any)["definition"].(map[string]any)["message"] != candidate["message"] {
		t.Fatalf("edit lost exact text: %+v", edited)
	}
	before = cursor()
	preview = run(0, "orch", "job", "rm", "j1")
	if preview["requiresConsent"] != true || preview["after"] != nil ||
		len(run(0, "orch", "job", "ls")["jobs"].([]any)) != 1 || cursor() != before {
		t.Fatalf("removal preview changed live jobs: %+v", preview)
	}
	removed := run(0, "orch", "job", "rm", "j1", "--yes")
	if removed["removed"] != true || removed["job"] != nil {
		t.Fatalf("remove = %+v", removed)
	}
	missing := run(3, "orch", "job", "show", "j1")
	if missing["error"].(map[string]any)["code"] != "ORCH_JOB_NOT_FOUND" {
		t.Fatalf("removed job still selectable: %+v", missing)
	}
	next := run(0, "orch", "job", "add", "--file", file, "--yes")
	if next["job"].(map[string]any)["displayId"] != "j2" {
		t.Fatalf("removed job number reused: %+v", next)
	}
}

func TestOrchTalkResumeCLIPreviewAndConsent(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	cli := systemApplication()
	cli.caller = callerSelector{}
	run := func(args ...string) map[string]any {
		t.Helper()
		var out, errOut bytes.Buffer
		if status := cli.run(t.Context(), append(args, "--json"), &out, &errOut); status != 0 {
			t.Fatalf("%v: exit %d, stdout %s, stderr %s", args, status, out.Bytes(), errOut.Bytes())
		}
		var result map[string]any
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("decode %s: %v", out.Bytes(), err)
		}
		return result
	}
	run("identity", "create", "Alice")
	run("identity", "create", "Bob")
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	windows := func() int {
		t.Helper()
		var n int
		if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM orchestration_talk_resumes").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	preview := run("orch", "talks", "resume", "Alice", "Bob")
	if preview["requiresConsent"] != true || preview["releases"] != float64(0) || windows() != 0 {
		t.Fatalf("preview = %+v, windows %d", preview, windows())
	}
	saved := run("orch", "talks", "resume", "Bob", "Alice", "--yes")
	if saved["requiresConsent"] != false || saved["changed"] != false || windows() != 1 {
		t.Fatalf("saved = %+v, windows %d", saved, windows())
	}
}

func TestOrchRouteAllowCLIDurationAndConsent(t *testing.T) {
	for text, want := range map[string]uint64{"30m": 1_800_000, "0.001s": 1, "1d": 86_400_000, "1.001ms": 0, "1.01d": 0, "+10": 0, "10.": 0, "5": 0, "": 0} {
		if got := orchDuration(text, core.OrchMaxGrantMs); got != want {
			t.Errorf("duration %q = %d, want %d", text, got, want)
		}
	}
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	t.Setenv(flavor.EnvHome, root.Dir)
	cli := systemApplication()
	cli.caller = callerSelector{}
	run := func(args ...string) map[string]any {
		t.Helper()
		var out, stderr bytes.Buffer
		status := cli.run(t.Context(), append(args, "--json"), &out, &stderr)
		var body map[string]any
		if err := json.Unmarshal(out.Bytes(), &body); status != 0 || err != nil {
			t.Fatalf("%v: exit %d stdout %s stderr %s (%v)", args, status, out.Bytes(), stderr.Bytes(), err)
		}
		return body
	}
	run("identity", "create", "Alice")
	run("identity", "create", "Bob")
	preview := run("orch", "route", "allow", "Alice", "Bob", "--until", "30m")
	if preview["requiresConsent"] != true || preview["configurationRevision"] != float64(0) ||
		preview["mutation"].(map[string]any)["untilMs"].(float64)-preview["previewAtMs"].(float64) != 1_800_000 {
		t.Fatalf("preview = %+v", preview)
	}
	saved := run("orch", "route", "allow", "Alice", "Bob", "--until", "30m", "--yes")
	if saved["requiresConsent"] != false || saved["changed"] != true || saved["configurationRevision"] != float64(1) {
		t.Fatalf("saved = %+v", saved)
	}
}
