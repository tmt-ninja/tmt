package run

import (
	"strings"
	"testing"
)

func TestHookProtocol(t *testing.T) {
	// Empty and unrelated batches must succeed without discovering Core.
	t.Setenv("TMT_EXECUTABLE", "invalid-relative-path")
	const empty = `{"version":1,"events":[]}`
	const ignored = `{"version":1,"events":[{"kind":"identity.created","identityId":"11111111-1111-4111-8111-111111111111"},{"kind":"identity.renamed","identityId":"bad"}]}`
	const rename = `{"version":1,"events":[{"kind":"identity.renamed","identityId":"11111111-1111-4111-8111-111111111111"}]}`
	for _, tc := range []struct {
		name, args, input string
		status            int
		output            string
	}{
		{"capabilities", "1 capabilities", "", 0, "TMT-HOOKS/1\nlifecycle_observations_v1\ncontext_v1\n"},
		{"missing", "", "", 2, ""},
		{"version", "2 context", "", 2, ""},
		{"unknown", "1 other", "", 2, ""},
		{"extra", "1 observe extra", empty, 2, ""},
		{"at limit", "1 observe", empty + strings.Repeat(" ", 65536-len(empty)), 0, ""},
		{"over limit", "1 observe", empty + strings.Repeat(" ", 65537-len(empty)), 2, ""},
		{"malformed", "1 observe", "{", 2, ""},
		{"bad version", "1 observe", `{"version":2,"events":[]}`, 2, ""},
		{"bad events", "1 observe", `{"version":1,"events":{}}`, 2, ""},
		{"unrelated", "1 observe", ignored, 0, ""},
		{"missing Core", "1 observe", rename, 1, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, diagnostics strings.Builder
			status := hook(strings.Fields(tc.args), strings.NewReader(tc.input), &out, &diagnostics)
			if status != tc.status || out.String() != tc.output || diagnostics.Len() != 0 {
				t.Fatalf("exit %d, stdout %q, stderr %q", status, out.String(), diagnostics.String())
			}
		})
	}
}
