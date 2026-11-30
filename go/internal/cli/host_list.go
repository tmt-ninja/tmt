package cli

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const driverRegistryLimit = 64 * 1024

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

func listDrivers(ctx context.Context, root home.Root, userHome string) output.Report {
	entries, err := host.ReadDriverInventory(ctx, root)
	switch {
	case errors.Is(err, host.ErrDriverRegistryInvalid), errors.Is(err, host.ErrDriverRegistryVersion):
		return bindingFailure("DRIVER_REGISTRY_INVALID", err.Error(), 1)
	case errors.Is(err, host.ErrDriverRegistryTooLarge):
		return bindingFailure("DRIVER_REGISTRY_UNAVAILABLE", "The driver registry is unavailable: "+err.Error(), 1)
	case err != nil:
		return bindingFailure("DRIVER_REGISTRY_UNAVAILABLE", "The driver registry is unavailable: Could not read a regular input file.", 1)
	default:
		return driverListReport{entries: entries, userHome: userHome}
	}
}

func checkDriverInventory(root home.Root) *output.Failure {
	const name = "drivers.json"
	invalid := func(message string) *output.Failure {
		return bindingFailure("DRIVER_REGISTRY_INVALID", message, 1)
	}
	unavailable := func() *output.Failure {
		return bindingFailure("DRIVER_REGISTRY_UNAVAILABLE", "The driver registry is unavailable.", 1)
	}
	dir, err := os.OpenRoot(root.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return unavailable()
	}
	defer dir.Close()
	info, err := dir.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > driverRegistryLimit {
		return unavailable()
	}
	file, err := dir.Open(name)
	if err != nil {
		return unavailable()
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return unavailable()
	}
	raw, err := io.ReadAll(io.LimitReader(file, driverRegistryLimit+1))
	if err != nil || len(raw) > driverRegistryLimit {
		return unavailable()
	}
	var doc struct {
		Version  *uint8           `json:"version"`
		Drivers  []jsontext.Value `json:"drivers"`
		Declined []string         `json:"declined"`
	}
	if err := json.Unmarshal(raw, &doc, json.RejectUnknownMembers(true)); err != nil || doc.Version == nil || doc.Drivers == nil {
		return invalid("The driver registry is not valid.")
	}
	if *doc.Version != 1 {
		return invalid("The driver registry uses an unsupported version.")
	}
	if len(doc.Drivers) != 0 {
		// NOT PORTED (CLI-42): External approval verification and driver registry admission.
		return bindingUnavailable("external driver approvals")
	}
	return nil
}

type hostLaunchDocument struct {
	Argv         []string `json:"argv"`
	Placeholders []string `json:"placeholders"`
}

type builtinHostDocument struct {
	Host   string             `json:"host"`
	State  string             `json:"state"`
	Launch hostLaunchDocument `json:"launch"`
}

type hostListReport struct {
	Version    int                   `json:"version"`
	Hosts      []builtinHostDocument `json:"hosts"`
	CallerHost *string               `json:"callerHost"`
}

const ptyHostLaunch = `[ -n "$2" ] || { echo 'tmt-launch: a command is required' >&2; exit 2; }; exec sh -c "$2"`

func builtinHost(name, command string) builtinHostDocument {
	return builtinHostDocument{Host: name, State: "builtin", Launch: hostLaunchDocument{
		Argv: []string{"sh", "-c", command, "tmt-launch", "{session}", "{command}"}, Placeholders: []string{"session", "command"},
	}}
}

// NOT PORTED (CLI-44): Approved external host launch templates.
func listHostTemplates(root home.Root, lookup func(string) (string, bool)) output.Report {
	if failure := checkDriverInventory(root); failure != nil {
		return failure
	}
	value := func(name string) string {
		text, _ := lookup(name)
		return text
	}
	var caller *string
	if value("TMT_PTY_PANE") != "" || value("TMT_PTY_SOCKET") != "" {
		host := "pty"
		caller = &host
	} else if value("TMUX") != "" || value("TMUX_PANE") != "" {
		host := "tmux"
		caller = &host
	}
	return hostListReport{Version: 1, Hosts: []builtinHostDocument{
		builtinHost("tmux", tmux.LaunchTemplateScript), builtinHost("pty", ptyHostLaunch),
	}, CallerHost: caller}
}

func (r hostListReport) JSON() any                  { return r }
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
		words := make([]string, 0, len(host.Launch.Argv))
		for _, word := range host.Launch.Argv {
			if word == "{session}" || word == "{command}" {
				words = append(words, word)
			} else {
				words = append(words, core.CommandWord(word))
			}
		}
		if err := clistyle.WriteDetail(w, term, "Host "+host.Host, []clistyle.DetailField{
			{Label: "source", Value: "built in"}, {Label: "opens a pane with", Value: strings.Join(words, " ")},
		}); err != nil {
			return err
		}
	}
	return nil
}
