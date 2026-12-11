//go:build darwin || linux

package claude

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ProveActivityRuntime proves, as ProveDigestPrompt does for a prompt, that
// the caller is the pane's main Claude process of this launch and that the
// event names the session already admitted for it. A zero incarnation is an
// unproved caller.
func ProveActivityRuntime(ctx context.Context, session string, capture StartupCapture, observer runtime.Observer) (core.ProcessIncarnation, error) {
	reportedPID, present := os.LookupEnv("CLAUDE_PID")
	return proveAdmittedHook(ctx, session, capture, observer, os.Getpid(), reportedPID, present)
}

// FormProviderVersion is native drivers/claude/forms.rs provider_version:
// the version of the verified provider process from its own executable's
// path. Nothing is run, so a hook never waits on the provider.
func FormProviderVersion(process core.ProcessIncarnation) *string {
	return formVersionFromPath(sys.ProcessExecutable(int(process.PID)))
}

// formVersionFromPath is native version_from_path: a native install runs
// …/claude/versions/<major>.<minor>.<patch>. Any other layout (an npm
// install runs node) has no version, and its forms are answered in the
// terminal.
func formVersionFromPath(executable string) *string {
	versions := filepath.Dir(executable)
	name := filepath.Base(executable)
	if executable == "" || filepath.Base(versions) != "versions" || filepath.Base(filepath.Dir(versions)) != "claude" {
		return nil
	}
	// Native channel.rs parse_build: exactly three decimal parts, none
	// empty or with a leading zero, each within u32.
	parts := strings.Split(name, ".")
	if len(parts) != 3 {
		return nil
	}
	for _, part := range parts {
		if part == "" || len(part) > 1 && part[0] == '0' || strings.Trim(part, "0123456789") != "" {
			return nil
		}
		if _, err := strconv.ParseUint(part, 10, 32); err != nil {
			return nil
		}
	}
	return &name
}
