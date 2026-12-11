package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestUpgradeIntegrationsValidatesTheBoundedWorker(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	active := filepath.Join(root.Dir, "active")
	const empty = `{"integrations":[],"error":null}`
	const row = `{"provider":"claude","settingsPath":"/fixture/settings.json","status":"needsApproval","reason":"missing_settings","message":"Kept settings","nextStep":"tmt setup claude"}`
	const valid = `{"integrations":[` + row + `],"error":null}`
	for _, tc := range []struct {
		name, body, reason string
		exit               int
		stderr             string
		truncated          bool
		err                error
	}{
		{name: "empty", body: empty},
		{name: "provider advice", body: valid},
		{name: "typed failure", body: `{"integrations":[],"error":{"reason":"invalid_record","message":"Preserved","nextStep":"tmt setup"}}`, reason: "invalid_record"},
		{name: "duplicate key", body: `{"integrations":[],"integrations":[],"error":null}`, reason: "refresh_unavailable"},
		{name: "missing next step", body: strings.ReplaceAll(valid, `,"nextStep":"tmt setup claude"`, ""), reason: "refresh_unavailable"},
		{name: "unknown nested field", body: strings.ReplaceAll(valid, `"nextStep":`, `"alien":null,"nextStep":`), reason: "refresh_unavailable"},
		{name: "null message", body: strings.ReplaceAll(valid, `"Kept settings"`, "null"), reason: "refresh_unavailable"},
		{name: "unknown status", body: strings.ReplaceAll(valid, "needsApproval", "other"), reason: "refresh_unavailable"},
		{name: "relative path", body: strings.ReplaceAll(valid, "/fixture/settings.json", "settings.json"), reason: "refresh_unavailable"},
		{name: "65 rows", body: `{"integrations":[` + strings.Repeat(row+",", 64) + row + `],"error":null}`, reason: "refresh_unavailable"},
		{name: "long message", body: strings.ReplaceAll(valid, "Kept settings", strings.Repeat("é", 2049)), reason: "refresh_unavailable"},
		{name: "stderr", body: empty, stderr: "unexpected", reason: "refresh_unavailable"},
		{name: "nonzero exit", body: empty, exit: 1, reason: "refresh_unavailable"},
		{name: "timeout", err: context.DeadlineExceeded, reason: "refresh_unavailable"},
		{name: "truncated", body: empty, truncated: true, reason: "refresh_unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			worker := upgradeCompactionWorker(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if spec.Path != active || !slices.Equal(spec.Args, []string{"__native-refresh-integrations", "--json"}) ||
					spec.Timeout != 30*time.Second || spec.MaxOut != 4<<20 ||
					!slices.Contains(spec.Env, home.EnvHome+"="+root.Dir) {
					t.Fatalf("unexpected integration worker invocation: %s %q with bounds %v/%d", spec.Path, spec.Args, spec.Timeout, spec.MaxOut)
				}
				return ports.Bounded{
					Stdout: []byte(tc.body), Stderr: []byte(tc.stderr), Truncated: tc.truncated, ExitCode: tc.exit,
				}, tc.err
			})
			result := runUpgradeIntegrations(t.Context(), worker, root, active, home.CompanionEnv(os.Environ(), root))
			reason := ""
			if result.Error != nil {
				reason = result.Error.Reason
			}
			if calls != 1 || result.Integrations == nil || reason != tc.reason {
				t.Fatalf("calls=%d integration report=%+v error=%+v", calls, result, result.Error)
			}
			report := upgradeReport{launcher: "/prefix/bin/tmt", integrations: &result}
			doc, err := json.Marshal(report.JSON())
			if err != nil || report.ExitStatus() != 0 || bytes.Contains(doc, []byte(`"error":{"code":`)) {
				t.Fatalf("integration worker outcome was not advisory: %s (%v)", doc, err)
			}
			if tc.reason != "" && !bytes.Contains(doc, []byte(`"integrationRefreshWarning":{"reason":"`+tc.reason+`"`)) {
				t.Fatalf("warning missing: %s", doc)
			}
			if tc.name == "provider advice" {
				var human bytes.Buffer
				if err := report.Human(&human); err != nil || !strings.Contains(human.String(), "needs approval") ||
					!strings.Contains(human.String(), "Kept settings; run tmt setup claude") {
					t.Fatalf("integration advice = %q, %v", human.String(), err)
				}
			}
		})
	}
}
