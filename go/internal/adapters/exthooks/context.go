package exthooks

import (
	"context"
	json "encoding/json/v2"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	contextOutput = 1024
	summaryLimit  = 240
)

// contextDeadline is native's shared cap on context calls. Only a fixture
// build with the contextcapfixture tag changes it (context_cap_fixture.go);
// the shipped build has no other way to.
var contextDeadline = 300 * time.Millisecond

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
	// Native extension_hooks.rs context_contributions :578-588: the consents
	// are read and the core executable resolved first; the shared cap starts
	// only then, bounded by the caller's own deadline.
	consents, err := approved(root)
	if err != nil || !slices.ContainsFunc(consents, func(consent Consent) bool {
		return slices.Contains(consent.Capabilities, ContextCapability)
	}) {
		return contributions
	}
	// Native core_executable::selected.
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return contributions
	}
	// The bytes an extension reads are native's, member order included
	// (:589, serde_json with preserve_order): version, then identityId.
	input, err := json.Marshal(struct {
		Version  int             `json:"version"`
		Identity core.IdentityID `json:"identityId"`
	}{Version: 1, Identity: identity})
	if err != nil {
		return contributions
	}
	ctx, cancel := context.WithTimeout(ctx, contextDeadline)
	defer cancel()
	deadline, _ := ctx.Deadline()
	for _, consent := range consents {
		if ctx.Err() != nil {
			break
		}
		if !consent.Verified(ContextCapability) {
			continue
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
		// An answer the runner returned without error is kept (native
		// :594-610): the deadline bounds the child through the runner, and
		// is not looked at again once the child has answered.
		result, err := runner.Run(ctx, spec)
		if err != nil || result.ExitCode != 0 || result.Truncated ||
			len(result.Stdout) > contextOutput || len(result.Stderr) > contextOutput {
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
