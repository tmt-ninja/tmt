package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/exthooks"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type hookConsentRow struct {
	Name          string   `json:"name"`
	Path          string   `json:"path"`
	Digest        string   `json:"digest"`
	Capabilities  []string `json:"capabilities"`
	ConsentedAtMs uint64   `json:"consentedAtMs"`
	Approved      bool     `json:"approved"`
}

func hookConsentProjection(consent exthooks.Consent, approved bool) hookConsentRow {
	return hookConsentRow{
		Name: consent.Name, Path: consent.Path, Digest: consent.Digest,
		Capabilities: consent.Capabilities, ConsentedAtMs: consent.ConsentedAtMs, Approved: approved,
	}
}

type extensionHooksReport struct {
	document any
	text     string
	changed  bool
}

func (r extensionHooksReport) JSON() any                  { return r.document }
func (r extensionHooksReport) HumanStream() output.Stream { return output.Stdout }
func (r extensionHooksReport) ExitStatus() int            { return 0 }
func (r extensionHooksReport) Human(w io.Writer) error {
	if r.changed {
		return clistyle.WriteSuccess(w, outputTerminal(w), r.text)
	}
	_, err := fmt.Fprintln(w, r.text)
	return err
}

func extensionHooksDisableReport(name string, changed bool) extensionHooksReport {
	text := fmt.Sprintf("Hooks for %s were not enabled.", name)
	if changed {
		text = fmt.Sprintf("Disabled hooks for %s.", name)
	}
	return extensionHooksReport{
		document: extensionReportDocument{{"name", name}, {"changed", changed}},
		text:     text, changed: changed,
	}
}

func runExtensionHooks(ctx context.Context, root home.Root, inv invocation) output.Report {
	if len(inv.path) == 2 {
		command := flavor.Binary + " extension hooks"
		return bindingFailure("USAGE_ERROR", fmt.Sprintf(
			"error: '%s' requires a subcommand but one was not provided\n  [subcommands: enable, disable, ls, list]\n\nUsage: %s [OPTIONS] <COMMAND>\n",
			command, command), 1)
	}
	switch inv.path[2] {
	case "enable":
		// Native extension_hooks_command.rs run: core_executable::selected.
		executable, err := invoke.CoreExecutable()
		if err != nil {
			return bindingFailure("EXTENSION_HOOKS_UNAVAILABLE", err.Error(), 1)
		}
		consent, err := exthooks.Enable(ctx, process.Runner{}, root, inv.operands[0], os.Getenv("PATH"), executable)
		if err != nil {
			return extensionHooksFailure(err)
		}
		return extensionHooksReport{
			document: map[string]any{"enabled": hookConsentProjection(consent, true)},
			text: fmt.Sprintf("Enabled hooks for %s (%s): %s.", consent.Name, consent.Path,
				strings.Join(consent.Capabilities, ", ")),
			changed: true,
		}
	case "disable":
		name := inv.operands[0]
		changed, err := exthooks.Disable(ctx, root, name)
		if err != nil {
			return extensionHooksFailure(err)
		}
		return extensionHooksDisableReport(name, changed)
	case "ls":
		consents, err := exthooks.List(root)
		if err != nil {
			return extensionHooksFailure(err)
		}
		rows := make([]hookConsentRow, 0, len(consents))
		lines := make([]string, 0, len(consents))
		programs := userstate.ReadPrograms(root)
		for _, consent := range consents {
			approved := programs.Approved(consent.Program())
			rows = append(rows, hookConsentProjection(consent, approved))
			line := fmt.Sprintf("%s  %s  %s", consent.Name, consent.Path, strings.Join(consent.Capabilities, ","))
			if !approved {
				line += "  not approved, so TMT does not start it; review it with: " + flavor.Binary + " " + approveCommand
			}
			lines = append(lines, line)
		}
		text := "No extension hooks are enabled."
		if len(lines) != 0 {
			text = strings.Join(lines, "\n")
		}
		return extensionHooksReport{document: map[string]any{"extensions": rows}, text: text}
	default:
		return bindingFailure("USAGE_ERROR", "Unknown extension hooks command.", 2)
	}
}

func extensionHooksFailure(err error) output.Report {
	var fault *exthooks.Fault
	if errors.As(err, &fault) {
		return bindingFailure(fault.Code, fault.Message, 1)
	}
	return bindingFailure("EXTENSION_HOOKS_UNAVAILABLE", err.Error(), 1)
}

// extensionHookInvocation mirrors native main::run: command output is
// presented before the committed observations are delivered.
func extensionHookInvocation(ctx context.Context, root home.Root, command string) (context.Context, func()) {
	if strings.HasPrefix(command, "__") {
		return ports.WithLifecycleCapture(ctx, nil), func() {}
	}
	collector := exthooks.NewCollector(root, process.Runner{})
	return collector.Context(ctx), func() { collector.Flush(context.WithoutCancel(ctx)) }
}
