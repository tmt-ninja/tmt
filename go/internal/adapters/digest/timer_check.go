package digest

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ScriptApproval must supply a trusted private executable pinned together
// with its arguments. No production caller grants approval.
type ScriptApproval func(core.DigestRuleCheck) (path string, args []string)

// CheckTimer returns the reason to suppress delivery, or "" on a match.
func CheckTimer(ctx context.Context, rule core.DigestRule, runner ports.Process, approval ScriptApproval) string {
	check := rule.Check
	switch check.Kind {
	case "none":
	case "script":
		if approval == nil {
			return "script_unapproved"
		}
		path, args := approval(check)
		if path == "" {
			return "script_unapproved"
		}
		out, err := runner.Run(ctx, ports.ProcessSpec{Path: path, Args: args, Env: []string{}, MaxOut: 8192, Timeout: time.Duration(check.TimeoutMs) * time.Millisecond})
		switch {
		case errors.Is(err, process.ErrChildCleanupUnconfirmed):
			return "cleanup_unconfirmed"
		case errors.Is(err, context.DeadlineExceeded):
			return "timeout"
		case err != nil || out.ExitCode != 0 || out.Truncated:
			return "script_failed"
		case len(out.Stdout) == 0:
			return "empty_stdout"
		}
	default:
		return "unsupported_check"
	}
	if rule.Mode != "enforce" {
		return "observe"
	}
	return ""
}
