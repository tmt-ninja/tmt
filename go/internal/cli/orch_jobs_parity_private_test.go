package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// TestOrchJobsAndReadsMatchNative pins native orch_command job writes and
// reads (CLI-33): a job's add, list, show, pause, resume, reassign, edit
// and removal, each previewed and consented as native does, in JSON and
// human form, on the config-write harness (private worlds, no tmux
// server). Job UUIDs in id and jobId fields are numbered by first use; instants, digests and
// identity ids are masked as in TestOrchConfigWriteMatchesNative.
func TestOrchJobsAndReadsMatchNative(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 120*time.Second)
	defer cancel()
	launcher := filepath.Join(t.TempDir(), flavor.Binary)
	buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt-go")
	runtimes := []orchParityRuntime{{"go", launcher, flavor.EnvHome}}
	if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && native != "" {
		runtimes = append(runtimes, orchParityRuntime{"native", native, "TMT_HOME"})
	}
	job := func(owner, message string) string {
		owned := ""
		if owner != "" {
			owned = `"ownerIdentityId":"` + owner + `",`
		}
		return `{` + owned + `"message":"` + message + `","schedule":{"kind":"every","zone":"UTC","seconds":60,"anchorMs":0}}`
	}
	steps := [][]string{
		{"orch", "job", "add", "--file", "job.json", "--json"},
		{"orch", "job", "add", "--file", "job.json"},
		{"orch", "job", "add", "--file", "job.json", "--yes", "--json"},
		{"orch", "job", "ls", "--json"},
		{"orch", "job", "ls"},
		{"orch", "job", "show", "j1", "--json"},
		{"orch", "job", "show", "j1"},
		{"orch", "job", "resume", "j1", "--yes", "--json"},
		{"orch", "job", "reassign", "j1", "Alice", "--json"},
		{"orch", "job", "reassign", "j1", "Alice", "--yes", "--json"},
		{"orch", "job", "reassign", "j1", "Nobody", "--yes", "--json"},
		{"orch", "job", "resume", "j1", "--yes", "--json"},
		{"orch", "job", "resume", "j1", "--yes"},
		{"orch", "job", "pause", "j1", "--json"},
		{"orch", "job", "pause", "j1", "--yes", "--json"},
		{"orch", "job", "pause", "j1", "--yes", "--json"},
		{"orch", "job", "pause", "j1", "--yes"},
		{"orch", "job", "edit", "j1", "--file", "edited.json", "--json"},
		{"orch", "job", "edit", "j1", "--file", "edited.json", "--yes", "--json"},
		{"orch", "job", "edit", "j9", "--file", "edited.json", "--json"},
		{"orch", "job", "show", "j1"},
		{"orch", "job", "rm", "j1", "--json"},
		{"orch", "job", "rm", "j1"},
		{"orch", "job", "rm", "j1", "--yes", "--json"},
		{"orch", "job", "show", "j1", "--json"},
		{"orch", "job", "add", "--file", "job.json", "--yes", "--json"},
		{"orch", "job", "ls"},
	}
	results := runOrchParitySteps(t, ctx, runtimes, steps, true, map[string]string{
		"job.json":    job("", "Check the build"),
		"edited.json": job("<Bob>", "Check the build and the docs"),
	})
	compareOrchParity(t, steps, results)

	// The read views on a world with one plan, its leads and a route.
	reads := [][]string{
		// The Digest tick publishes its receiving settings (seeded).
		{"<publish digest>"},
		{"orch", "plan", "add", "--file", "quiet.json", "--yes", "--json"},
		{"orch", "leads", "set", "Alice", "--yes", "--json"},
		{"orch", "--json"},
		{"orch"},
		{"orch", "--range", "7d", "--json"},
		{"orch", "plan", "ls", "--json"},
		{"orch", "plan", "ls"},
		{"orch", "plan", "show", "Quiet", "--json"},
		{"orch", "plan", "show", "Quiet"},
		{"orch", "plan", "show", "Nope", "--json"},
		{"orch", "preview", "--file", "rival.json", "--json"},
		{"orch", "preview", "--file", "rival.json"},
		{"orch", "why", "Alice", "--json"},
		{"orch", "why", "Alice"},
		{"orch", "why", "req_11111111-1111-4111-8111-111111111111", "--json"},
		{"orch", "why", "req_11111111-1111-4111-8111-111111111111"},
		{"orch", "routes", "--json"},
		{"orch", "routes"},
		{"orch", "routes", "--member", "ali", "--json"},
		{"orch", "talks", "--json"},
		{"orch", "talks"},
	}
	results = runOrchParitySteps(t, ctx, runtimes, reads, false, map[string]string{
		"quiet.json": orchPlanFixture(1, true, "Quiet", 10),
		"rival.json": strings.Replace(orchPlanFixture(1, true, "Rival", 20), "2222", "3333", 1),
	})
	compareOrchParity(t, reads, results)
}
