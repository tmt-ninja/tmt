package install

import (
	"context"
	json "encoding/json/v2"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func claudePickerHint(ctx context.Context, cwd, executable string) string {
	if executable == "" {
		return ""
	}
	result, err := (process.Runner{}).Run(ctx, ports.ProcessSpec{
		Path: executable, Dir: cwd, Env: os.Environ(),
		Args: []string{"plugin", "list", "--json"}, Timeout: 5 * time.Second, MaxOut: 256 * 1024,
	})
	if err != nil || result.ExitCode != 0 {
		return ""
	}
	var output any
	if json.Unmarshal(result.Stdout, &output) != nil {
		return ""
	}
	plugins, ok := output.([]any)
	if !ok {
		return ""
	}
	knownShape := len(plugins) == 0
	for _, plugin := range plugins {
		record, _ := plugin.(map[string]any)
		id, ok := record["id"].(string)
		knownShape = knownShape || ok
		if ok && strings.HasPrefix(id, "tmt-picker@") {
			return ""
		}
	}
	if !knownShape {
		return ""
	}
	return "Claude Code is installed without the tmt-picker plugin. Add it: claude plugin marketplace add tmt-ninja/tmt && claude plugin install tmt-picker@tmt"
}
