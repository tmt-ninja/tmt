package api

import (
	"encoding/json"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestAPIPlanAddWithoutIDOrRevisionUsesSameIDAndConflictsOnPlanChange(t *testing.T) {
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		if w.rt.name != "go" {
			return
		}
		const ada = "00000000-0000-4000-8000-000000000002"
		const stamp = "1970-01-01T00:00:01Z"
		if res := w.api("orchestration.read", map[string]any{"view": "plans"}); res.status != 0 {
			t.Fatalf("open db: %s", res.stdout)
		}
		w.exec(`INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime)
			VALUES (?, 'Ada', 'ada', ?, ?, 'saved')`, ada, stamp, stamp)

		candidate := map[string]any{
			"name":     "Quiet",
			"priority": 10,
			"enabled":  true,
			"targets":  []map[string]any{{"kind": "all"}},
			"schedule": map[string]any{"kind": "always"},
			"fields":   map[string]any{"sending": "paused"},
		}
		preview := w.api("orchestration.write", map[string]any{
			"phase":    "preview",
			"mutation": map[string]any{"kind": "plan.add", "candidate": candidate},
		})
		if preview.status != 0 {
			t.Fatalf("preview failed: %s", preview.stdout)
		}
		var previewDoc struct {
			ConfigurationRevision uint64 `json:"configurationRevision"`
			PreviewAtMs           uint64 `json:"previewAtMs"`
			PreviewDigest         string `json:"previewDigest"`
			RequiresConsent       bool   `json:"requiresConsent"`
			Mutation              struct {
				Kind      string `json:"kind"`
				Candidate struct {
					ID       string `json:"id"`
					Revision uint64 `json:"revision"`
				} `json:"candidate"`
			} `json:"mutation"`
		}
		if err := json.Unmarshal(preview.stdout, &previewDoc); err != nil {
			t.Fatalf("decode preview: %v (%s)", err, preview.stdout)
		}
		generatedID := previewDoc.Mutation.Candidate.ID
		if !previewDoc.RequiresConsent || !core.ValidUUID(generatedID) || previewDoc.Mutation.Candidate.Revision != 1 {
			t.Fatalf("unexpected preview: %+v", previewDoc)
		}

		// Denied write (consent: false) saves nothing.
		denied := w.api("orchestration.write", map[string]any{
			"phase":                         "apply",
			"mutation":                      preview.body["mutation"],
			"expectedConfigurationRevision": previewDoc.ConfigurationRevision,
			"previewAtMs":                   previewDoc.PreviewAtMs,
			"previewDigest":                 previewDoc.PreviewDigest,
			"consent":                       false,
		})
		if denied.status == 0 {
			t.Fatalf("denied write succeeded: %s", denied.stdout)
		}

		// Another plan added between preview and approval makes the first approval conflict.
		rivalPreview := w.api("orchestration.write", map[string]any{
			"phase": "preview",
			"mutation": map[string]any{
				"kind": "plan.add",
				"candidate": map[string]any{
					"name":     "Rival",
					"priority": 20,
					"enabled":  true,
					"targets":  []map[string]any{{"kind": "all"}},
					"schedule": map[string]any{"kind": "always"},
					"fields":   map[string]any{"sending": "leads"},
				},
			},
		})
		if rivalPreview.status != 0 {
			t.Fatalf("rival preview failed: %s", rivalPreview.stdout)
		}
		rivalApply := w.api("orchestration.write", map[string]any{
			"phase":                         "apply",
			"mutation":                      rivalPreview.body["mutation"],
			"expectedConfigurationRevision": rivalPreview.body["configurationRevision"],
			"previewAtMs":                   rivalPreview.body["previewAtMs"],
			"previewDigest":                 rivalPreview.body["previewDigest"],
			"consent":                       true,
		})
		if rivalApply.status != 0 {
			t.Fatalf("rival apply failed: %s", rivalApply.stdout)
		}

		stale := w.api("orchestration.write", map[string]any{
			"phase":                         "apply",
			"mutation":                      preview.body["mutation"],
			"expectedConfigurationRevision": previewDoc.ConfigurationRevision,
			"previewAtMs":                   previewDoc.PreviewAtMs,
			"previewDigest":                 previewDoc.PreviewDigest,
			"consent":                       true,
		})
		if stale.status == 0 || errorCode(stale.body) != "ORCH_CONFLICT" {
			t.Fatalf("stale apply = %d %s, want ORCH_CONFLICT", stale.status, stale.stdout)
		}

		// Fresh preview + apply saves the exact same generated ID.
		fresh := w.api("orchestration.write", map[string]any{
			"phase":    "preview",
			"mutation": map[string]any{"kind": "plan.add", "candidate": candidate},
		})
		if fresh.status != 0 {
			t.Fatalf("fresh preview failed: %s", fresh.stdout)
		}
		var freshDoc struct {
			Mutation struct {
				Candidate struct {
					ID string `json:"id"`
				} `json:"candidate"`
			} `json:"mutation"`
		}
		if err := json.Unmarshal(fresh.stdout, &freshDoc); err != nil {
			t.Fatalf("decode fresh preview: %v", err)
		}
		applied := w.api("orchestration.write", map[string]any{
			"phase":                         "apply",
			"mutation":                      fresh.body["mutation"],
			"expectedConfigurationRevision": fresh.body["configurationRevision"],
			"previewAtMs":                   fresh.body["previewAtMs"],
			"previewDigest":                 fresh.body["previewDigest"],
			"consent":                       true,
		})
		if applied.status != 0 || applied.body["changed"] != true {
			t.Fatalf("fresh apply = %d %s", applied.status, applied.stdout)
		}
		plans := w.api("orchestration.read", map[string]any{"view": "plans"})
		var list struct {
			Plans []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Revision uint64 `json:"revision"`
			} `json:"plans"`
		}
		if err := json.Unmarshal(plans.stdout, &list); err != nil || len(list.Plans) != 2 {
			t.Fatalf("plans = %s (%v), want 2 plans", plans.stdout, err)
		}
		var found bool
		for _, p := range list.Plans {
			if p.ID == freshDoc.Mutation.Candidate.ID && p.Name == "Quiet" && p.Revision == 1 {
				found = true
			}
		}
		if !found {
			t.Fatalf("stored plans %+v missing generated ID %q", list.Plans, freshDoc.Mutation.Candidate.ID)
		}
	})
}
