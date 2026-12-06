package api

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// orchestration.write for the configuration mutations Ops publishes (native write.rs: leads.set,
// focus.set, focus.clear, plan.rm), the path of Ops' lead publish (membership/publish.rs): the
// talks view's leads, a preview, its apply with consent, and the refusals of a bad envelope, a bad
// selector, a non-lead actor and a stale approval. Masked: *Ms clock values and the
// preview digest, which hashes them.
func TestAPIOrchestrationConfigWritesMatchNativeBytes(t *testing.T) {
	clock := regexp.MustCompile(`"([a-zA-Z]+Ms)":\d+`)
	digest := regexp.MustCompile(`"previewDigest":"[0-9a-f]{64}"`)
	answers := map[string]string{}
	forEachAPIRuntime(t, func(t *testing.T, w *apiWorld) {
		const ada = "00000000-0000-4000-8000-000000000002"
		const bob = "00000000-0000-4000-8000-000000000001"
		mask := func(data []byte) string {
			return digest.ReplaceAllString(clock.ReplaceAllString(string(data), `"$1":0`), `"previewDigest":"<digest>"`)
		}
		var out []string
		write := func(input map[string]any) apiResult {
			t.Helper()
			res := w.api("orchestration.write", input)
			out = append(out, mask(res.stdout))
			return res
		}
		apply := func(preview apiResult) apiResult {
			t.Helper()
			body := preview.body
			if preview.status != 0 {
				t.Fatalf("preview = %s", preview.stdout)
			}
			return write(map[string]any{"phase": "apply", "mutation": body["mutation"],
				"expectedConfigurationRevision": body["configurationRevision"], "previewAtMs": body["previewAtMs"],
				"previewDigest": body["previewDigest"], "consent": true})
		}
		talks := func(wantIDs ...string) {
			t.Helper()
			res := w.api("orchestration.read", map[string]any{"view": "talks", "limit": 1})
			var body struct {
				Leads []struct {
					IdentityID string `json:"identityId"`
				} `json:"leads"`
			}
			if err := json.Unmarshal(res.stdout, &body); res.status != 0 || err != nil || len(body.Leads) != len(wantIDs) {
				t.Fatalf("talks = %s (%v), want lead IDs %v", res.stdout, err, wantIDs)
			}
			for i, id := range wantIDs {
				if body.Leads[i].IdentityID != id {
					t.Fatalf("talks lead at %d = %q, want %q", i, body.Leads[i].IdentityID, id)
				}
			}
			out = append(out, mask(res.stdout))
		}
		talks()
		// The first read opens this arm's private database. Give each arm
		// the same IDs, in the opposite order from the names and input.
		const stamp = "1970-01-01T00:00:01Z"
		w.exec(`INSERT INTO identities (id, name, canonical_name, created_at, updated_at, lifetime)
			VALUES (?, 'Ada', 'ada', ?, ?, 'saved'), (?, 'Bob', 'bob', ?, ?, 'saved')`, ada, stamp, stamp, bob, stamp, stamp)
		leads := map[string]any{"kind": "leads.set", "identityIds": []string{ada, bob}}
		first := write(map[string]any{"phase": "preview", "mutation": leads})
		if applied := apply(first); applied.status != 0 {
			t.Fatalf("apply = %s", applied.stdout)
		}
		talks(bob, ada)
		// The first preview's approval is stale once its revision moved.
		apply(first)
		// A verified non-lead actor may not change the leads.
		write(map[string]any{"phase": "preview", "mutation": map[string]any{"kind": "leads.set",
			"identityIds": []string{bob}, "actorId": "00000000-0000-4000-8000-000000000009"}})
		cleared := write(map[string]any{"phase": "preview", "mutation": map[string]any{"kind": "leads.set", "identityIds": []string{}}})
		apply(cleared)
		talks()
		focus := write(map[string]any{"phase": "preview", "mutation": map[string]any{"kind": "focus.set",
			"identityId": ada, "startMs": 1_800_000_000_000, "endMs": 1_800_000_600_000}})
		apply(focus)
		apply(write(map[string]any{"phase": "preview", "mutation": map[string]any{"kind": "focus.clear", "identityId": ada}}))
		for _, bad := range []map[string]any{
			{"phase": "preview", "mutation": map[string]any{"kind": "plan.rm", "plan": "Missing"}},
			{"phase": "preview", "mutation": map[string]any{"kind": "plan.rm", "plan": " "}},
			{"phase": "preview", "mutation": map[string]any{"kind": "plan.rm", "plan": "a\tb"}},
			{"phase": "preview", "mutation": map[string]any{"kind": "leads.set", "identityIds": []string{"not-a-uuid"}}},
			{"phase": "preview", "mutation": map[string]any{"kind": "leads.set", "identityIds": []string{ada}, "extra": 1}},
			{"phase": "preview", "mutation": map[string]any{"kind": "leads.set"}},
			{"phase": "apply", "mutation": leads, "consent": false},
		} {
			write(bad)
		}
		answers[w.rt.name] = strings.Join(out, "\n")
	})
	if native, ok := answers["native"]; ok && answers["go"] != native {
		t.Fatalf("orchestration config writes differ\n    go: %s\nnative: %s", answers["go"], native)
	}
}
