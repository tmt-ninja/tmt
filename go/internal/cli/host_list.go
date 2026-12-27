package cli

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/hostgrammar"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type driverListReport struct {
	entries  []host.DriverInventoryEntry
	userHome string
}

// driverDocument is native driver_command.rs record_json (:36-63), in its
// written order: name, version, path, sha256, protocol, ops, callerEnv (a
// host driver's), approvedAtMs, then launch or the runtime members.
func driverDocument(entry host.DriverInventoryEntry) *orderedDocument {
	row := (&orderedDocument{}).put("name", entry.Name)
	if caps := entry.Host; caps != nil {
		row.put("version", caps.Version).put("path", entry.Path).put("sha256", entry.Digest).
			put("protocol", entry.Protocol).put("ops", caps.Ops).put("callerEnv", append([]string{}, caps.CallerEnv...)).
			put("approvedAtMs", entry.ApprovedAtMs)
		if caps.Launch != nil {
			row.put("launch", *caps.Launch)
		}
		if caps.StateDir {
			row.put("stateDir", true)
		}
	} else if caps := entry.Runtime; caps != nil {
		row.put("version", caps.Version).put("path", entry.Path).put("sha256", entry.Digest).
			put("protocol", entry.Protocol).put("ops", caps.Ops).put("approvedAtMs", entry.ApprovedAtMs).
			put("kind", "runtime").put("executables", caps.Executables).put("claims", caps.Claims).
			put("env", append([]string{}, caps.Env...)).put("sessionEnv", caps.SessionEnv).
			put("hooks", caps.Hooks).put("locations", entry.Locations)
	} else {
		row.put("path", entry.Path).put("sha256", entry.Digest).put("protocol", entry.Protocol).
			put("approvedAtMs", entry.ApprovedAtMs)
	}
	return row
}

func (r driverListReport) JSON() any {
	// Native driver_command.rs :258-263: state and reason follow the record.
	rows := make([]jsontext.Value, 0, len(r.entries))
	for _, entry := range r.entries {
		rows = append(rows, driverDocument(entry).put("state", entry.State).put("reason", entry.Reason).value())
	}
	return map[string][]jsontext.Value{"drivers": rows}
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
			{Text: mark.Glyph(clistyle.CurrentGlyphs()), Token: mark.Token()}, {Text: entry.Name}, {Text: version},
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
		action := "driver install " + target
		if entry.Unapproved {
			action = approveCommand
		}
		table.AddAction(flavor.Binary+" "+action, cells...)
	}
	count := len(r.entries)
	return clistyle.WriteList(w, outputTerminal(w), []clistyle.ListSection{
		{Title: title, Count: &count, Rows: table, Note: strings.Join(reasons, " · ")},
	})
}

func driverInventory(ctx context.Context, root home.Root) ([]host.DriverInventoryEntry, *output.Failure) {
	return driverInventoryResult(host.ReadDriverInventory(ctx, root))
}

func driverInventoryResult(entries []host.DriverInventoryEntry, err error) ([]host.DriverInventoryEntry, *output.Failure) {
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
	var entries []host.DriverInventoryEntry
	var failure *output.Failure
	if flavor.NativeCompatible && !flavor.Trial {
		executable, _ := os.Executable()
		entries, failure = driverInventoryResult(host.ReadDriverInventoryWithRenewal(ctx, root, process.Runner{}, executable, os.Environ()))
	} else {
		entries, failure = driverInventory(ctx, root)
	}
	if failure != nil {
		return failure
	}
	return driverListReport{entries: entries, userHome: userHome}
}

// Automatic approval runs before ordinary host routing and grammar reads.
// Driver ls owns a separate compatible-only path.
func refreshShippedHostApproval(ctx context.Context, root home.Root, inv invocation, stderr io.Writer) {
	if !flavor.NativeCompatible || flavor.Trial || !shippedHostApprovalEligible(inv) {
		return
	}
	executable, err := os.Executable()
	if err != nil {
		return
	}
	for _, notice := range host.RefreshShippedDrivers(ctx, root, process.Runner{}, executable, os.Environ()) {
		_ = success(stderr, notice)
	}
}

// registersExternalHosts is native main.rs's order: every command reaching
// main.rs:173 registers the approved hosts; discover (discovery_command.rs
// :147) and guarded add (binding_command.rs:1217) register the drivers they
// admitted themselves, and providers show returns first.
func registersExternalHosts(inv invocation) bool {
	if len(inv.path) == 0 {
		return false
	}
	switch inv.path[0] {
	case "discover", "providers":
		return false
	case "add":
		return !inv.has("expect")
	}
	return true
}

func shippedHostApprovalEligible(inv invocation) bool {
	if isHostList(inv.path) || inv.help || inv.version || len(inv.path) == 0 || strings.HasPrefix(inv.path[0], "__") {
		return false
	}
	switch inv.path[0] {
	case "api", "completion", "discover", "driver", "extension", "learn", "mcp", "workspace":
		return false
	case "add":
		return !inv.has("expect")
	case "ls":
		return !inv.has("detected")
	default:
		return true
	}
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
	if err != nil {
		return driverWriteFailure(err)
	}
	if kind == "" {
		return bindingFailure("DRIVER_NOT_FOUND", fmt.Sprintf("No host driver named %s is approved.", name), 1)
	}
	return driverRemovalReport{name: name, kind: kind}
}

func driverWriteFailure(err error) *output.Failure {
	switch {
	case errors.Is(err, host.ErrDriverRegistryInvalid), errors.Is(err, host.ErrDriverRegistryVersion),
		errors.Is(err, host.ErrDriverRegistryOutputBound):
		return bindingFailure("DRIVER_REGISTRY_INVALID", err.Error(), 1)
	case errors.Is(err, host.ErrDriverUnsafe):
		return bindingFailure("DRIVER_UNSAFE", strings.TrimPrefix(err.Error(), host.ErrDriverUnsafe.Error()+": "), 1)
	case errors.Is(err, host.ErrDriverRefused):
		return bindingFailure("DRIVER_REFUSED", strings.TrimPrefix(err.Error(), host.ErrDriverRefused.Error()+": "), 1)
	default:
		return bindingFailure("DRIVER_REGISTRY_UNAVAILABLE", "The driver registry is unavailable: "+err.Error(), 1)
	}
}

type driverApprovalReport struct{ entry host.DriverInventoryEntry }

func (r driverApprovalReport) JSON() any {
	return map[string]any{"approved": driverDocument(r.entry).value()}
}
func (r driverApprovalReport) HumanStream() output.Stream { return output.Stdout }
func (r driverApprovalReport) ExitStatus() int            { return 0 }
func (r driverApprovalReport) Human(w io.Writer) error {
	return success(w, "Approved "+driverApprovalKind(r.entry)+" driver "+r.entry.Name+". Remove it with: "+flavor.Binary+" driver rm "+r.entry.Name)
}

func driverApprovalKind(entry host.DriverInventoryEntry) string {
	if entry.Runtime != nil {
		return "runtime"
	}
	return "host"
}

func (app application) runDriverInstall(ctx context.Context, root home.Root, userHome string, inv invocation, stdout, stderr io.Writer) int {
	fail := func(failure *output.Failure) int { return publish(stdout, stderr, failure, inv.json) }
	path := inv.operands[0]
	approval, err := host.InspectDriver(ctx, root, process.Runner{}, path, userHome, os.Environ())
	if err != nil {
		return fail(driverWriteFailure(err))
	}
	entry := approval.Entry()
	kind := driverApprovalKind(entry)
	if !inv.json {
		if err := writeDriverPreview(stdout, root, entry); err != nil {
			return fail(bindingFailure("DRIVER_IO_ERROR", "Could not show the driver.", 1))
		}
	}
	if !inv.has("yes") {
		diagnostic, _ := stderr.(*os.File)
		if clistyle.DetectInteraction(inv.json, app.stdin, nil, diagnostic).Prompt() != clistyle.Interactive {
			return fail(bindingFailure("DRIVER_CONSENT_REQUIRED",
				"Approving "+kind+" driver "+entry.Name+" requires explicit --yes; nothing changed.", 1))
		}
		declinedKind := "Host"
		if kind == "runtime" {
			declinedKind = "Runtime"
		}
		accepted, err := askOrchWriteConsent(app.stdin, stderr, "Approve "+kind+" driver "+entry.Name,
			declinedKind+" driver "+entry.Name+" was not approved; nothing changed.")
		if err != nil {
			return fail(bindingFailure("DRIVER_IO_ERROR", "Could not ask for consent.", 1))
		}
		if !accepted {
			return 0
		}
	}
	entry, err = host.CommitDriverApproval(ctx, root, approval)
	if err != nil {
		return fail(driverWriteFailure(err))
	}
	return publish(stdout, stderr, driverApprovalReport{entry}, inv.json)
}

func writeDriverPreview(w io.Writer, root home.Root, entry host.DriverInventoryEntry) error {
	if caps := entry.Runtime; caps != nil {
		var locations driverprotocol.LocationsResponse
		if err := json.Unmarshal(entry.Locations, &locations); err != nil {
			return err
		}
		hooks := "none"
		if caps.Hooks != nil {
			events := make([]string, 0, len(caps.Hooks.Events))
			for _, event := range caps.Hooks.Events {
				events = append(events, event.Name)
			}
			hooks = strings.Join(events, ", ")
		}
		value := func(s *string) string {
			if s == nil {
				return "none"
			}
			return *s
		}
		return writeApprovalDetail(w, "Runtime driver "+entry.Name, []clistyle.DetailField{
			{Label: "version", Value: caps.Version}, {Label: "protocol", Value: strconv.FormatUint(uint64(entry.Protocol), 10)},
			{Label: "executable", Value: entry.Path}, {Label: "sha256", Value: entry.Digest},
			{Label: "operations", Value: strings.Join(caps.Ops, ", ")},
			{Label: "executables", Value: strings.Join(caps.Executables, ", ")},
			{Label: "claims", Value: strconv.FormatBool(caps.Claims)},
			{Label: "argv rule", Value: "Direct launch; argv[0] must be a declared executable, never a shell."},
			{Label: "env", Value: strings.Join(caps.Env, ", ")}, {Label: "sessionEnv", Value: value(caps.SessionEnv)},
			{Label: "hooks", Value: hooks}, {Label: "configDirs", Value: strings.Join(locations.ConfigDirs, ", ")},
			{Label: "skills", Value: locations.Skills}, {Label: "hookSettings", Value: value(locations.HookSettings)},
			{Label: "transcriptRoot", Value: value(locations.TranscriptRoot)},
		})
	}
	return writeHostDriverPreview(w, root, entry)
}

func writeHostDriverPreview(w io.Writer, root home.Root, entry host.DriverInventoryEntry) error {
	caps := entry.Host
	reads := "nothing"
	if len(caps.CallerEnv) > 0 {
		reads = strings.Join(caps.CallerEnv, ", ")
	}
	fields := []clistyle.DetailField{
		{Label: "version", Value: caps.Version}, {Label: "protocol", Value: strconv.FormatUint(uint64(entry.Protocol), 10)},
		{Label: "executable", Value: entry.Path}, {Label: "sha256", Value: entry.Digest},
		{Label: "operations", Value: strings.Join(caps.Ops, ", ")}, {Label: "reads", Value: reads},
	}
	if caps.Launch != nil {
		fields = append(fields, clistyle.DetailField{Label: "opens panes with", Value: strings.Join(*caps.Launch, " ")})
	}
	if caps.StateDir {
		fields = append(fields, clistyle.DetailField{Label: "keeps its own state in", Value: host.DriverStateDir(root, entry.Name)})
	}
	if err := writeApprovalDetail(w, "Host driver "+entry.Name, fields); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "TMT will run this program for these operations whenever it works with %s panes.\n", entry.Name)
	return err
}

// writeApprovalDetail shows what the user is asked to approve.
func writeApprovalDetail(w io.Writer, title string, fields []clistyle.DetailField) error {
	for i := range fields {
		fields[i].Value = approvalText(fields[i].Value)
	}
	return clistyle.WriteDetail(w, outputTerminal(w), approvalText(title), fields)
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
		// Native host_command.rs document (:39-41): version, then hosts.
		return (&orderedDocument{}).put("version", r.Version).put("hosts", r.Hosts).value()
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
