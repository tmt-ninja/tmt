package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestOrchPlanAddWithoutIDOrRevisionAndFieldErrors(t *testing.T) {
	dir := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(dir, "state"))
	t.Setenv(flavor.EnvHome, root.Dir)

	run := func(args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		status := Main(args, &stdout, &stderr)
		return status, stdout.String(), stderr.String()
	}

	if status, out, errOut := run("identity", "create", "Alice", "--json"); status != 0 {
		t.Fatalf("identity create: %d out=%s err=%s", status, out, errOut)
	}

	planListCount := func() int {
		t.Helper()
		status, out, errOut := run("orch", "plan", "ls", "--json")
		if status != 0 {
			t.Fatalf("orch plan ls: %d out=%s err=%s", status, out, errOut)
		}
		var view struct {
			Plans []orchestration.PlanDocument `json:"plans"`
		}
		if err := json.Unmarshal([]byte(out), &view); err != nil {
			t.Fatalf("decode plan ls: %v (%s)", err, out)
		}
		return len(view.Plans)
	}

	writePlan := func(name, content string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 1. Preview without id or revision succeeds, generates a canonical ID at revision 1, and stores nothing.
	minimalFile := writePlan("minimal.json", `{
		"name": "Quiet hours",
		"priority": 10,
		"enabled": true,
		"targets": [{"kind": "all"}],
		"schedule": {"kind": "always"},
		"fields": {"sending": "paused"}
	}`)

	status, out, errOut := run("orch", "plan", "add", "--file", minimalFile, "--json")
	if status != 0 || errOut != "" {
		t.Fatalf("preview minimal plan: status=%d out=%s err=%s", status, out, errOut)
	}
	var previewDoc struct {
		RequiresConsent bool `json:"requiresConsent"`
		Mutation        struct {
			Kind      string                     `json:"kind"`
			Candidate orchestration.PlanDocument `json:"candidate"`
		} `json:"mutation"`
	}
	if err := json.Unmarshal([]byte(out), &previewDoc); err != nil {
		t.Fatalf("decode preview: %v (%s)", err, out)
	}
	if !previewDoc.RequiresConsent || previewDoc.Mutation.Kind != "plan.add" ||
		!core.ValidUUID(previewDoc.Mutation.Candidate.ID) || previewDoc.Mutation.Candidate.Revision != 1 {
		t.Fatalf("unexpected preview doc: %+v", previewDoc)
	}
	if got := planListCount(); got != 0 {
		t.Fatalf("preview stored %d plans, want 0", got)
	}

	// Non-interactive human preview (no --yes) also stores nothing.
	if status, _, errOut := run("orch", "plan", "add", "--file", minimalFile); status != 0 || errOut != "" {
		t.Fatalf("human preview: status=%d err=%s", status, errOut)
	}
	if got := planListCount(); got != 0 {
		t.Fatalf("human preview stored %d plans, want 0", got)
	}

	// 2. Approved write (--yes) generates a canonical ID at revision 1 and uses the same ID in preview and stored plan.
	status, out, errOut = run("orch", "plan", "add", "--file", minimalFile, "--yes", "--json")
	if status != 0 || errOut != "" {
		t.Fatalf("apply minimal plan: status=%d out=%s err=%s", status, out, errOut)
	}
	var applyDoc struct {
		Changed               bool   `json:"changed"`
		ConfigurationRevision uint64 `json:"configurationRevision"`
		Preview               struct {
			Mutation struct {
				Candidate orchestration.PlanDocument `json:"candidate"`
			} `json:"mutation"`
		} `json:"preview"`
	}
	if err := json.Unmarshal([]byte(out), &applyDoc); err != nil {
		t.Fatalf("decode apply: %v (%s)", err, out)
	}
	generatedID := applyDoc.Preview.Mutation.Candidate.ID
	if !applyDoc.Changed || applyDoc.ConfigurationRevision != 1 || !core.ValidUUID(generatedID) ||
		applyDoc.Preview.Mutation.Candidate.Revision != 1 {
		t.Fatalf("unexpected apply doc: %+v", applyDoc)
	}

	status, out, _ = run("orch", "plan", "show", "Quiet hours", "--json")
	if status != 0 || !strings.Contains(out, generatedID) {
		t.Fatalf("stored plan does not match generated ID %q: status=%d out=%s", generatedID, status, out)
	}

	// 3. plan set still requires id and checks existing revision.
	status, out, _ = run("orch", "plan", "set", "Quiet hours", "--file", minimalFile, "--yes", "--json")
	if status != 1 || !strings.Contains(out, `"code":"ORCH_INPUT_INVALID"`) || !strings.Contains(out, `"field":"id"`) || !strings.Contains(out, `"reason":"missing"`) {
		t.Fatalf("plan set without id = %d %s", status, out)
	}
	staleSet := writePlan("stale-set.json", `{
		"id": "`+generatedID+`",
		"name": "Quiet hours",
		"revision": 2,
		"priority": 10,
		"enabled": false,
		"targets": [{"kind": "all"}],
		"schedule": {"kind": "always"},
		"fields": {"sending": "paused"}
	}`)
	if status, out, _ := run("orch", "plan", "set", "Quiet hours", "--file", staleSet, "--yes", "--json"); status != 5 || !strings.Contains(out, `"code":"ORCH_CONFLICT"`) {
		t.Fatalf("plan set stale revision = %d %s", status, out)
	}

	// 4. Every invalid-input case names its field or position in both text and --json, and saves nothing.
	beforeCount := planListCount()
	invalidCases := []struct {
		name      string
		body      string
		wantCode  string
		wantExit  int
		wantField string
	}{
		{
			name:      "empty file",
			body:      "",
			wantCode:  "ORCH_INPUT_INVALID",
			wantExit:  1,
			wantField: "file",
		},
		{
			name:      "invalid json",
			body:      `{"name": "Bad",`,
			wantCode:  "ORCH_INPUT_INVALID",
			wantExit:  1,
			wantField: "line 1, column 16",
		},
		{
			name:      "unknown field",
			body:      `{"name":"Unknown","priority":20,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{},"bogus":1}`,
			wantCode:  "ORCH_INPUT_INVALID",
			wantExit:  1,
			wantField: "bogus",
		},
		{
			name:      "missing field",
			body:      `{"name":"Missing","priority":20,"enabled":true,"targets":[{"kind":"all"}],"fields":{}}`,
			wantCode:  "ORCH_INPUT_INVALID",
			wantExit:  1,
			wantField: "schedule",
		},
		{
			name:      "wrong type",
			body:      `{"name":"WrongType","priority":"twenty","enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`,
			wantCode:  "ORCH_INPUT_INVALID",
			wantExit:  1,
			wantField: "priority",
		},
		{
			name:      "duplicate name",
			body:      `{"name":"Quiet hours","priority":20,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"always"},"fields":{}}`,
			wantCode:  "ORCH_CONFLICT",
			wantExit:  5,
			wantField: "name",
		},
		{
			name:      "invalid schedule",
			body:      `{"name":"BadSched","priority":20,"enabled":true,"targets":[{"kind":"all"}],"schedule":{"kind":"daily","start":"99:00","end":"17:00"},"fields":{}}`,
			wantCode:  "ORCH_INPUT_INVALID",
			wantExit:  1,
			wantField: "schedule.start",
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			f := writePlan(strings.ReplaceAll(tc.name, " ", "-")+".json", tc.body)

			// JSON mode
			status, out, errOut := run("orch", "plan", "add", "--file", f, "--json")
			if status != tc.wantExit || errOut != "" {
				t.Fatalf("json status=%d want=%d out=%s err=%s", status, tc.wantExit, out, errOut)
			}
			var doc struct {
				Error struct {
					Code    string `json:"code"`
					Message string `json:"message"`
					Field   string `json:"field"`
					Reason  string `json:"reason"`
				} `json:"error"`
				Changed *bool `json:"changed"`
			}
			if err := json.Unmarshal([]byte(out), &doc); err != nil {
				t.Fatalf("decode error json: %v (%s)", err, out)
			}
			if doc.Error.Code != tc.wantCode || doc.Error.Field != tc.wantField || doc.Error.Reason == "" ||
				doc.Changed == nil || *doc.Changed {
				t.Fatalf("json error = %+v, want code=%q field=%q reason!=\"\" changed=false", doc, tc.wantCode, tc.wantField)
			}

			// Text mode
			status, out, errOut = run("orch", "plan", "add", "--file", f)
			if status != tc.wantExit || out != "" {
				t.Fatalf("text status=%d want=%d out=%q err=%q", status, tc.wantExit, out, errOut)
			}
			if !strings.Contains(errOut, tc.wantField) {
				t.Fatalf("text stderr %q does not name %q", errOut, tc.wantField)
			}
		})
	}

	if got := planListCount(); got != beforeCount {
		t.Fatalf("invalid inputs changed stored plan count from %d to %d", beforeCount, got)
	}

	// 5. Complete document with explicit id and revision 1 still works.
	const explicitID = "44444444-4444-4444-8444-444444444444"
	completeFile := writePlan("complete.json", `{
		"id": "`+explicitID+`",
		"name": "Complete plan",
		"revision": 1,
		"priority": 15,
		"enabled": true,
		"targets": [{"kind": "all"}],
		"schedule": {"kind": "always"},
		"fields": {"sending": "leads"}
	}`)
	if status, out, errOut := run("orch", "plan", "add", "--file", completeFile, "--yes", "--json"); status != 0 || errOut != "" ||
		!strings.Contains(out, explicitID) || !strings.Contains(out, `"changed":true`) {
		t.Fatalf("complete plan add = %d out=%s err=%s", status, out, errOut)
	}

	// 6. Cancelled (EOF) and denied ("n") consent answers never approve a write.
	for _, tc := range []struct {
		name  string
		input string
	}{
		{"cancelled EOF", ""},
		{"denied n", "n\n"},
	} {
		accepted, err := readOrchWriteAnswer(strings.NewReader(tc.input))
		if err != nil || accepted {
			t.Fatalf("%s: accepted=%v err=%v, want false, nil", tc.name, accepted, err)
		}
	}
}
