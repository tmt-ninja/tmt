package exthooks

import (
	"context"
	json "encoding/json/v2"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	contextDeadline = 300 * time.Millisecond
	contextOutput   = 1024
	summaryLimit    = 240
)

// ContextContribution attributes untrusted summary text to the consented extension.
type ContextContribution struct {
	Extension string `json:"extension"`
	Summary   string `json:"summary"`
}

// ContextContributions asks consented extensions about an already verified
// identity. The caller owns that verification. Plugins receive only the ID
// and protocol version, and all invocations share the same deadline.
func ContextContributions(ctx context.Context, root home.Root, runner ports.Process, identity core.IdentityID) []ContextContribution {
	contributions := []ContextContribution{}
	if _, nested := invoke.LookupEnv(deliveryMarker); nested || !core.IsCanonicalIdentityID(string(identity)) {
		return contributions
	}
	ctx, cancel := context.WithTimeout(ctx, contextDeadline)
	defer cancel()
	consents, err := List(root)
	if err != nil {
		return contributions
	}
	var executable string
	var input []byte
	deadline, _ := ctx.Deadline()
	for _, consent := range consents {
		if ctx.Err() != nil {
			break
		}
		if !consent.Verified(ContextCapability) {
			continue
		}
		if executable == "" {
			// Native extension_hooks.rs context_contributions: core_executable::selected.
			executable, err = invoke.CoreExecutable()
			if err != nil {
				break
			}
			input, err = json.Marshal(struct {
				Identity core.IdentityID `json:"identityId"`
				Version  int             `json:"version"`
			}{Identity: identity, Version: 1})
			if err != nil {
				break
			}
		}
		spec, err := hookProcess(root, executable, consent.Path, "context")
		if err != nil {
			continue
		}
		spec.Stdin = input
		spec.Timeout = time.Until(deadline)
		spec.MaxOut = contextOutput
		if spec.Timeout <= 0 {
			break
		}
		result, err := runner.Run(ctx, spec)
		if err != nil || result.ExitCode != 0 || result.Truncated ||
			len(result.Stdout) > contextOutput || len(result.Stderr) > contextOutput || ctx.Err() != nil || !time.Now().Before(deadline) {
			continue
		}
		if summary := decodeSummary(result.Stdout); summary != "" {
			contributions = append(contributions, ContextContribution{Extension: consent.Name, Summary: summary})
		}
	}
	return contributions
}

func decodeSummary(data []byte) string {
	var reply struct {
		Summary string `json:"summary"`
	}
	if json.Unmarshal(data, &reply, json.RejectUnknownMembers(true)) != nil ||
		strings.TrimSpace(reply.Summary) == "" || utf8.RuneCountInString(reply.Summary) > summaryLimit {
		return ""
	}
	return reply.Summary
}
