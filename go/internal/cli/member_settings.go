//go:build darwin || linux

package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/headless"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

func (app application) runMemberSettings(ctx context.Context, root home.Root, inv invocation) output.Report {
	app, closeStore, failure := app.openRestartStore(ctx, root)
	if failure != nil {
		return failure
	}
	defer closeStore()
	identity, err := app.namedIdentity(ctx, root, inv.operands[0])
	if err != nil {
		return bindingFailure("IDENTITY_ERROR", "Could not read the member.", 1)
	}
	if identity == nil {
		return identityMissing(inv.operands[0])
	}
	set := map[string]any{}
	for _, key := range []string{"model", "effort", "fast"} {
		if value, ok := inv.options[key]; ok {
			if key == "fast" {
				if value != "on" && value != "off" {
					return bindingFailure("USAGE_ERROR", "Use --fast on or --fast off.", 1)
				}
				set[key] = value == "on"
			} else {
				set[key] = value
			}
		}
	}
	doc, fault := api.MemberSettings(ctx, root, app.store, headless.SettingsRequest{IdentityID: identity.ID, Set: set})
	if fault != nil {
		return bindingFailure(fault.Code, fault.Message, 1)
	}
	return memberSettingsReport{doc}
}

type memberSettingsReport struct{ *headless.SettingsDocument }

func (r memberSettingsReport) JSON() any                  { return r.SettingsDocument }
func (r memberSettingsReport) ExitStatus() int            { return 0 }
func (r memberSettingsReport) HumanStream() output.Stream { return output.Stdout }
func (r memberSettingsReport) Human(w io.Writer) error {
	var out strings.Builder
	out.WriteString("Next turn\n")
	show := func(name string, s headless.Setting) {
		value := fmt.Sprint(s.Value)
		if s.Value == nil {
			value = "unknown"
		}
		if name == "fast" {
			if s.Value == true {
				value = "on"
			} else if s.Value == false {
				value = "off"
			}
		}
		fmt.Fprintf(&out, "  %s  %s (%s)", name, clistyle.Escape(value), s.Source)
		if s.Running != nil {
			fmt.Fprintf(&out, ", running with %s", clistyle.Escape(fmt.Sprint(s.Running)))
		}
		if s.Reason != "" {
			fmt.Fprintf(&out, "  %s", clistyle.Escape(s.Reason))
		}
		out.WriteByte('\n')
	}
	show("model", r.Model)
	show("effort", r.Effort)
	show("fast", r.Fast)
	show("permission", r.Permission)
	show("MCP", r.MCP)
	_, err := io.WriteString(w, out.String())
	return err
}
