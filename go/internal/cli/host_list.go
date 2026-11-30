package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type driverListReport struct {
	entries  []host.DriverInventoryEntry
	userHome string
}

func (r driverListReport) JSON() any {
	rows := make([]map[string]any, 0, len(r.entries))
	for _, entry := range r.entries {
		row := map[string]any{
			"name": entry.Name, "path": entry.Path, "sha256": entry.Digest,
			"protocol": entry.Protocol, "approvedAtMs": entry.ApprovedAtMs,
			"state": entry.State, "reason": entry.Reason,
		}
		if caps := entry.Host; caps != nil {
			row["version"], row["ops"] = caps.Version, caps.Ops
			row["callerEnv"] = append([]string{}, caps.CallerEnv...)
			if caps.Launch != nil {
				row["launch"] = *caps.Launch
			}
		} else if caps := entry.Runtime; caps != nil {
			row["version"], row["ops"], row["kind"] = caps.Version, caps.Ops, "runtime"
			row["executables"], row["claims"] = caps.Executables, caps.Claims
			row["env"], row["sessionEnv"] = append([]string{}, caps.Env...), caps.SessionEnv
			row["hooks"], row["locations"] = caps.Hooks, entry.Locations
		}
		rows = append(rows, row)
	}
	return map[string][]map[string]any{"drivers": rows}
}

func (r driverListReport) HumanStream() output.Stream { return output.Stdout }
func (r driverListReport) ExitStatus() int            { return 0 }
func (r driverListReport) Human(w io.Writer) error {
	if len(r.entries) == 0 {
		_, err := fmt.Fprintln(w, "No host drivers are approved.")
		return err
	}
	table := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnFixed, clistyle.ColumnFixed, clistyle.ColumnDetail)
	title := "host drivers"
	var reasons []string
	for _, entry := range r.entries {
		var version string
		if entry.Runtime != nil {
			title = "drivers"
			version = entry.Runtime.Version
		} else {
			version = entry.Host.Version
		}
		mark := clistyle.MarkRunning
		switch entry.State {
		case "missing":
			mark = clistyle.MarkOffline
		case "changed":
			mark = clistyle.MarkFailed
		}
		cells := []clistyle.Cell{
			{Text: mark.Symbol(), Token: mark.Token()}, {Text: entry.Name}, {Text: version},
			{Text: entry.State}, {Text: clistyle.HomePath(entry.Path, r.userHome)},
		}
		if entry.Reason == nil {
			table.AddRow(cells...)
			continue
		}
		reasons = append(reasons, entry.Name+": "+*entry.Reason)
		target := entry.Path
		if entry.FirstParty {
			target = entry.Name
		}
		table.AddAction(flavor.Binary+" driver install "+target, cells...)
	}
	count := len(r.entries)
	return clistyle.WriteList(w, outputTerminal(w), []clistyle.ListSection{
		{Title: title, Count: &count, Rows: table, Note: strings.Join(reasons, " · ")},
	})
}

func driverInventory(ctx context.Context, root home.Root) ([]host.DriverInventoryEntry, *output.Failure) {
	entries, err := host.ReadDriverInventory(ctx, root)
	switch {
	case errors.Is(err, host.ErrDriverRegistryInvalid), errors.Is(err, host.ErrDriverRegistryVersion):
		return nil, bindingFailure("DRIVER_REGISTRY_INVALID", err.Error(), 1)
	case errors.Is(err, host.ErrDriverRegistryTooLarge):
		return nil, bindingFailure("DRIVER_REGISTRY_UNAVAILABLE", "The driver registry is unavailable: "+err.Error(), 1)
	case err != nil:
		return nil, bindingFailure("DRIVER_REGISTRY_UNAVAILABLE", "The driver registry is unavailable: Could not read a regular input file.", 1)
	default:
		return entries, nil
	}
}

func listDrivers(ctx context.Context, root home.Root, userHome string) output.Report {
	entries, failure := driverInventory(ctx, root)
	if failure != nil {
		return failure
	}
	return driverListReport{entries: entries, userHome: userHome}
}

type driverRemovalReport struct {
	name string
	kind string
}

func (r driverRemovalReport) JSON() any                  { return map[string]string{"removed": r.name} }
func (r driverRemovalReport) HumanStream() output.Stream { return output.Stdout }
func (r driverRemovalReport) ExitStatus() int            { return 0 }
func (r driverRemovalReport) Human(w io.Writer) error {
	if r.kind == "runtime" {
		return success(w, "Removed runtime driver "+r.name+".")
	}
	return success(w, "Removed host driver "+r.name+". Its bindings stay stored and read as unavailable until it is approved again.")
}

func removeDriver(ctx context.Context, root home.Root, name string) output.Report {
	kind, err := host.RemoveDriverApproval(ctx, root, name)
	switch {
	case errors.Is(err, host.ErrDriverRegistryInvalid), errors.Is(err, host.ErrDriverRegistryVersion),
		errors.Is(err, host.ErrDriverRegistryOutputBound):
		return bindingFailure("DRIVER_REGISTRY_INVALID", err.Error(), 1)
	case err != nil:
		return bindingFailure("DRIVER_REGISTRY_UNAVAILABLE", "The driver registry is unavailable: "+err.Error(), 1)
	case kind == "":
		return bindingFailure("DRIVER_NOT_FOUND", fmt.Sprintf("No host driver named %s is approved.", name), 1)
	default:
		return driverRemovalReport{name: name, kind: kind}
	}
}

type hostLaunchDocument struct {
	Argv         []string `json:"argv"`
	Placeholders []string `json:"placeholders"`
}

type hostTemplateDocument struct {
	Host   string              `json:"host"`
	State  string              `json:"state"`
	Launch *hostLaunchDocument `json:"launch"`
}

type hostListReport struct {
	Version         int                    `json:"version"`
	Hosts           []hostTemplateDocument `json:"hosts"`
	CallerHost      *string                `json:"callerHost"`
	callerAmbiguous bool
}

const ptyHostLaunch = `[ -n "$2" ] || { echo 'tmt-launch: a command is required' >&2; exit 2; }; exec sh -c "$2"`

func builtinHost(name, command string) hostTemplateDocument {
	return hostTemplateDocument{Host: name, State: "builtin", Launch: &hostLaunchDocument{
		Argv: []string{"sh", "-c", command, "tmt-launch", "{session}", "{command}"}, Placeholders: []string{"session", "command"},
	}}
}

func listHostTemplates(ctx context.Context, root home.Root, lookup func(string) (string, bool)) output.Report {
	entries, failure := driverInventory(ctx, root)
	if failure != nil {
		return failure
	}
	report := hostListReport{Version: 1, Hosts: []hostTemplateDocument{
		builtinHost("tmux", tmux.LaunchTemplateScript), builtinHost("pty", ptyHostLaunch),
	}}
	var externalCaller string
	var ambiguous bool
	named := func(key string) bool {
		value, present := lookup(key)
		return present && value != ""
	}
	for _, entry := range entries {
		caps := entry.Host
		if caps == nil {
			continue
		}
		if slices.ContainsFunc(caps.CallerEnv, named) {
			switch {
			case externalCaller == "":
				externalCaller = entry.Name
			case externalCaller != entry.Name:
				ambiguous = true
			}
		}
		row := hostTemplateDocument{Host: entry.Name, State: entry.State}
		if entry.State == "ok" && caps.Launch != nil {
			if launch, err := hostgrammar.NewLaunchTemplate(*caps.Launch); err == nil {
				row.Launch = &hostLaunchDocument{Argv: launch.Argv(), Placeholders: slices.Clone(hostgrammar.Placeholders[:])}
			}
		}
		report.Hosts = append(report.Hosts, row)
	}
	pty := named("TMT_PTY_PANE") || named("TMT_PTY_SOCKET")
	var caller string
	switch {
	case ambiguous || pty && externalCaller != "":
		report.callerAmbiguous = true
	case pty:
		caller = "pty"
	case named("TMUX") || named("TMUX_PANE"):
		caller = "tmux"
	default:
		caller = externalCaller
	}
	if caller != "" {
		report.CallerHost = &caller
	}
	return report
}

func (r hostListReport) JSON() any {
	if r.callerAmbiguous {
		return map[string]any{"version": r.Version, "hosts": r.Hosts}
	}
	return r
}

func (r hostListReport) HumanStream() output.Stream { return output.Stdout }
func (r hostListReport) ExitStatus() int            { return 0 }
func (r hostListReport) Human(w io.Writer) error {
	term := outputTerminal(w)
	for i, host := range r.Hosts {
		if i > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		template := "none"
		if host.Launch != nil {
			words := make([]string, 0, len(host.Launch.Argv))
			for _, word := range host.Launch.Argv {
				if hostgrammar.IsPlaceholder(word) {
					words = append(words, word)
				} else {
					words = append(words, core.CommandWord(word))
				}
			}
			template = strings.Join(words, " ")
		}
		source := "built in"
		if host.State != "builtin" {
			source = "driver (" + host.State + ")"
		}
		if err := clistyle.WriteDetail(w, term, "Host "+host.Host, []clistyle.DetailField{
			{Label: "source", Value: source}, {Label: "opens a pane with", Value: template},
		}); err != nil {
			return err
		}
	}
	return nil
}
