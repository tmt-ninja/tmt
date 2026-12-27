package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type extensionProduct struct {
	name, description, explore string
	dependencies               []string
}

var officialExtensions = []extensionProduct{
	{name: "ops", description: "Add the terminal workspace", explore: "Explore the terminal workspace"},
	{name: "remote", description: "Add browser connections and cloud setup", explore: "Explore browser connections and cloud setup"},
	{name: "page", description: "Add browser spaces; needs remote", explore: "Explore browser spaces", dependencies: []string{"remote"}},
	{name: "digest", description: "Add batched agent attention", explore: "Explore batched agent attention"},
}

type extensionListRow struct {
	Name         string                             `json:"name"`
	Official     bool                               `json:"official"`
	Installed    bool                               `json:"installed"`
	Version      *string                            `json:"version"`
	Missing      bool                               `json:"missing"`
	Dependencies []string                           `json:"dependencies"`
	Channel      *string                            `json:"channel"`
	Pinned       *string                            `json:"pinned"`
	Commands     []string                           `json:"commands"`
	ShadowedBy   []string                           `json:"shadowedBy"`
	Status       string                             `json:"status,omitempty"`
	Path         string                             `json:"path,omitempty"`
	Detail       string                             `json:"detail,omitempty"`
	Hint         string                             `json:"hint,omitempty"`
	CLI          *install.ExtensionCLICompatibility `json:"cli,omitempty"`
	Uses         []install.ExtensionUseFacts        `json:"uses,omitempty"`
	Update       string                             `json:"update,omitempty"`
	onPath       bool
	notes        []string
}

// MarshalJSON writes the row as native builds and then publishes it (setup.rs
// Entry::facts, list_upgrade.rs :272-343): the facts, channel, pinned,
// commands, onPath, shadowedBy, update when checked, a partial removal's
// status and hint, then cli and uses, and last an issue's status, path,
// detail and hint. Native then removes onPath from every row (:399-401);
// under serde_json's preserve_order that is a swap remove, so the row's last
// member stands where onPath stood.
func (row extensionListRow) MarshalJSON() ([]byte, error) {
	var document orderedDocument
	document.put("name", row.Name).put("official", row.Official).put("installed", row.Installed).
		put("version", row.Version).put("missing", row.Missing).put("dependencies", row.Dependencies).
		put("channel", row.Channel).put("pinned", row.Pinned).put("commands", row.Commands).
		put("onPath", row.onPath).put("shadowedBy", row.ShadowedBy)
	if row.Update != "" {
		document.put("update", row.Update)
	}
	if row.Status == "" && row.Hint != "" {
		document.put("hint", row.Hint)
	}
	partial := row.Status == "partiallyRemoved"
	if partial {
		document.put("status", row.Status).put("hint", row.Hint)
	}
	if row.CLI != nil {
		document.put("cli", row.CLI)
	}
	if len(row.Uses) != 0 {
		document.put("uses", row.Uses)
	}
	if row.Status != "" && !partial {
		document.put("status", row.Status).put("path", row.Path).put("detail", row.Detail).put("hint", row.Hint)
	}
	document.swapRemove("onPath")
	return document.bytes(), nil
}

type extensionAction struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Args        []string `json:"argv"`
	Description string   `json:"description"`
}

type extensionListReport struct {
	Extensions []extensionListRow `json:"extensions"`
	Guidance   struct {
		Actions []extensionAction `json:"actions"`
	} `json:"guidance"`
}

func (r extensionListReport) JSON() any                  { return r }
func (r extensionListReport) HumanStream() output.Stream { return output.Stdout }
func (r extensionListReport) ExitStatus() int            { return 0 }

func (r extensionListReport) Human(w io.Writer) error {
	columns := []clistyle.Column{clistyle.ColumnName, clistyle.ColumnDetail}
	showUpdate := slices.ContainsFunc(r.Extensions, func(row extensionListRow) bool { return row.Update != "" })
	if showUpdate {
		columns = append(columns, clistyle.ColumnFixed)
	}
	table := clistyle.NewTable(columns...)
	add := func(name string, detail clistyle.Cell, update string) {
		cells := []clistyle.Cell{{Text: name}, detail}
		if showUpdate {
			cells = append(cells, clistyle.Cell{Text: update})
		}
		table.AddRow(cells...)
	}
	userHome, _ := processHome()
	for _, row := range r.Extensions {
		status := "not installed"
		switch {
		case row.Status == "partiallyRemoved":
			status = "partially removed; finish with: " + row.Hint
		case row.Status != "":
			status = fmt.Sprintf("%s: %s (%s)", row.Status, clistyle.HomePath(row.Path, userHome), row.Detail)
		case row.Version != nil:
			status = *row.Version
			if row.Pinned != nil {
				status += " (pinned " + *row.Pinned + ")"
			}
		}
		var update string
		if row.Update != "" {
			update = "update: " + row.Update
		}
		add(row.Name, clistyle.Cell{Text: status}, update)
		for _, note := range row.notes {
			add("", clistyle.Cell{Text: note, Token: clistyle.TokenDim}, "")
		}
		for _, path := range row.ShadowedBy {
			add("", clistyle.Cell{
				Text: "shadowed on PATH by " + clistyle.HomePath(path, userHome), Token: clistyle.TokenDim,
			}, "")
		}
	}
	count := len(r.Extensions)
	return clistyle.WriteList(w, outputTerminal(w), []clistyle.ListSection{{Title: "extensions", Count: &count, Rows: table}})
}

type extensionLatestVersion func(context.Context, string, release.NativeChannel) (string, error)

func (app application) listExtensions(ctx context.Context, inv invocation, searchPath string) output.Report {
	var latest extensionLatestVersion
	if inv.has("check") {
		latest = app.extensionLatest
		if latest == nil {
			latest = publishedReleaseSource().LatestExtensionVersion
		}
	}
	// Native prefix() (extension_install_command.rs :155-162), the one every
	// extension command shares.
	prefix := inv.options["prefix"]
	if !inv.has("prefix") {
		var err error
		if prefix, err = defaultInstallPrefix(); err != nil {
			return bindingFailure("EXTENSION_INSTALL_FAILED", err.Error(), 1)
		}
	}
	return readExtensionListing(ctx, prefix, nonDefaultExtensionPrefix(prefix), searchPath, install.DetectedGuidanceAgent(searchPath), latest, nil)
}

// nonDefaultExtensionPrefix is native non_default: the prefix a suggested
// command has to name, empty for the default installation prefix.
func nonDefaultExtensionPrefix(prefix string) string {
	fallback, err := defaultInstallPrefix()
	if err != nil || canonicalExtensionPath(prefix) == canonicalExtensionPath(fallback) {
		return ""
	}
	return prefix
}

func readExtensionListing(ctx context.Context, prefix, prefixArg, searchPath, agent string, latest extensionLatestVersion, confirmed map[string]string) extensionListReport {
	report := extensionListReport{}
	var recovery []extensionAction
	for _, product := range officialExtensions {
		installation := install.ReadExtensionInstallation(prefix, product.name, Version)
		name := product.name
		if name == "page" && installation.Missing {
			if old, err := install.PreviousPageExtension(prefix); err == nil && !old.Missing {
				if _, err := os.Stat(filepath.Join(prefix, "bin", "tmt-colab")); err == nil {
					name, installation = "colab", old
				}
			}
		}
		command := "tmt-" + name
		path := filepath.Join(prefix, "bin", command)
		row := extensionListRow{
			Name: name, Official: true, Installed: installation.Version != nil,
			Missing: installation.Missing, Version: installation.Version, Channel: installation.Channel, Pinned: installation.Pinned,
			Dependencies: append([]string{}, product.dependencies...), Commands: []string{command},
			ShadowedBy: extensionShadows(command, path, searchPath), Status: installation.Status, Detail: installation.Detail, CLI: installation.CLI,
		}
		if name == "colab" && row.Pinned != nil {
			row.Hint = pageReplacementHint(prefix)
			row.notes = append(row.notes, row.Hint)
		}
		for _, use := range installation.Uses {
			row.Uses = append(row.Uses, use.ExtensionUseFacts)
			if use.Available {
				row.notes = append(row.notes, fmt.Sprintf("%s: uses %s %s, available", use.Label, use.Extension, use.Requires))
			} else {
				row.notes = append(row.notes, use.ListingHint(prefixArg))
			}
		}
		if row.CLI != nil && !row.CLI.Compatible {
			recovery = appendExtensionAction(recovery, extensionAction{"repair-cli", "repair", []string{flavor.Binary, "upgrade"}, "Update TMT before using this extension"})
			row.notes = append([]string{fmt.Sprintf("requires tmt %s or newer (running %s); run tmt upgrade", strings.TrimPrefix(row.CLI.Requires, ">="), row.CLI.Running)}, row.notes...)
		}
		removal := []string{flavor.Binary, "extension", "rm", product.name, "--yes", "--prefix", prefix}
		switch row.Status {
		case "partiallyRemoved":
			row.Hint = extensionCommand(removal)
			recovery = append(recovery, extensionAction{"repair-" + product.name, "repair", removal, "Finish removing this installation"})
		case "unmanaged":
			row.Path = path
			invocation := []string{flavor.Binary, "extension", "install", product.name, "--yes", "--prefix", prefix}
			row.Hint = "move or remove " + core.CommandWord(path) + ", then install the managed one with: " + extensionCommand(invocation)
			row.notes = append(row.notes, row.Hint)
		case "repairRequired":
			row.Path = path
			repair := extensionRepairArgv(product.name, installation.Repair.Prefix, installation.Repair.RequiresArchive)
			row.Hint = "repair this release with: " + extensionCommand(repair)
			row.notes = append(row.notes, row.Hint)
			recovery = append(recovery, extensionAction{"repair-" + product.name, "repair", repair, "Repair this release"})
		case "invalid":
			row.Path = path
			row.Hint = "remove its commands with: " + extensionCommand(removal) + ", then reinstall it"
			row.notes = append(row.notes, row.Hint)
			recovery = append(recovery, extensionAction{"repair-" + product.name, "repair", removal, "Remove invalid commands before reinstalling"})
		}
		if latest != nil {
			channel := release.NativeAlpha
			if row.Channel != nil {
				channel = release.NativeChannel(*row.Channel)
			}
			version, err := latest(ctx, product.name, channel)
			switch {
			case product.name == "page" && (row.Missing || name == "colab") && errors.Is(err, release.ErrNativePointerMissing):
				row.Update = "unpublished"
			case err != nil:
				row.Update = "unknown"
			case name == "colab":
				row.Update = "available"
			case row.Version == nil || install.ExtensionVersionNewer(version, *row.Version):
				row.Update = "available"
			default:
				row.Update = "current"
			}
		} else if version, ok := confirmed[product.name]; ok && row.Version != nil && version == *row.Version {
			row.Update = "current"
		}
		// Native list_upgrade.rs :284-289: every row says whether the command
		// PATH selects is this prefix's own, both sides canonical; a prefix
		// with no such command is not on PATH.
		if selected, found := invoke.FindExecutable(command, searchPath); found {
			own, ownErr := filepath.EvalSymlinks(path)
			chosen, chosenErr := filepath.EvalSymlinks(selected)
			row.onPath = ownErr == nil && chosenErr == nil && canonicalExtensionPath(own) == canonicalExtensionPath(chosen)
		}
		report.Extensions = append(report.Extensions, row)
	}
	report.Guidance.Actions = extensionListActions(report.Extensions, recovery, prefixArg, agent)
	return report
}

func withoutPageInstall(actions []extensionAction) []extensionAction {
	return slices.DeleteFunc(actions, func(action extensionAction) bool { return action.ID == "install-page" })
}

func extensionListActions(rows []extensionListRow, recovery []extensionAction, prefixArg, agent string) []extensionAction {
	var uses, installs []extensionAction
	if agent != "" {
		uses = append(uses, extensionAction{"run-agent", "use", []string{flavor.Binary, "run", agent}, "Start an agent with TMT"})
	} else {
		uses = append(uses, extensionAction{"setup", "use", []string{flavor.Binary, "setup"}, "Set up agents and optional features"})
	}

	ready := func(row extensionListRow) bool {
		return row.Installed && row.onPath && row.Update == "current" && row.Status == "" && len(row.ShadowedBy) == 0 &&
			(row.CLI == nil || row.CLI.Compatible)
	}
	readyPage := slices.ContainsFunc(rows, func(row extensionListRow) bool { return row.Name == "page" && ready(row) }) &&
		slices.ContainsFunc(rows, func(row extensionListRow) bool { return row.Name == "remote" && ready(row) })
	for i, row := range rows {
		product := officialExtensions[i]
		if row.Name == "colab" {
			uses = appendExtensionAction(uses, extensionAction{"upgrade", "use", []string{flavor.Binary, "upgrade"}, "Review available updates"})
			continue
		}
		if row.Update == "unpublished" {
			continue
		}
		if row.Missing && len(row.ShadowedBy) == 0 {
			args := []string{flavor.Binary, "extension", "install", product.name, "--yes"}
			if prefixArg != "" {
				args = append(args, "--prefix", prefixArg)
			}
			installs = append(installs, extensionAction{"install-" + product.name, "install", args, product.description})
		} else if ready(row) {
			uses = currentExtensionActions(uses, product, readyPage)
		} else if row.Status == "" || row.Status == "unmanaged" {
			uses = appendExtensionAction(uses, extensionAction{"upgrade", "use", []string{flavor.Binary, "upgrade"}, "Review available updates"})
			uses = append(uses, extensionAction{"help-" + product.name, "use", []string{flavor.Binary, product.name, "--help"}, product.explore})
		}
	}
	return append(append(recovery, uses[:min(len(uses), 5)]...), installs...)
}

func currentExtensionActions(actions []extensionAction, product extensionProduct, readyPage bool) []extensionAction {
	add := func(id string, argv []string, description string) {
		actions = appendExtensionAction(actions, extensionAction{id, "use", append([]string{flavor.Binary}, argv...), description})
	}
	switch product.name {
	case "ops":
		add("ops-ui", []string{"ops", "ui"}, "Open the terminal workspace")
	case "page":
		if !readyPage {
			add("help-page", []string{"page", "--help"}, product.explore)
		}
	case "remote":
		if readyPage {
			add("page-serve", []string{"page", "serve"}, "Start the browser space and its Remote door")
		} else {
			add("remote-serve", []string{"remote", "serve"}, "Start the browser door")
		}
		add("remote-pair", []string{"remote", "pair"}, "After the door starts, pair your browser (user action)")
		add("remote-deploy", []string{"remote", "deploy", "firestore", "--help"}, "Inspect cloud sharing setup and approval")
	default:
		add("help-"+product.name, []string{product.name, "--help"}, product.explore)
	}
	return actions
}

func appendExtensionAction(actions []extensionAction, next extensionAction) []extensionAction {
	if slices.ContainsFunc(actions, func(prior extensionAction) bool { return slices.Equal(prior.Args, next.Args) }) {
		return actions
	}
	return append(actions, next)
}

// extensionCommand is native install_guidance::command: every word through
// core's command word (tmt-core names.rs command_word), which leaves only
// ASCII letters, digits and "-._" bare, so a path is always quoted. The
// adapter's wider ExtensionCommandWord is native uses.rs shell_word and
// belongs to the declared-use lines only.
func extensionCommand(argv []string) string {
	words := make([]string, len(argv))
	for i, word := range argv {
		words[i] = core.CommandWord(word)
	}
	return strings.Join(words, " ")
}

func canonicalExtensionPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		if absolute, err := filepath.Abs(resolved); err == nil {
			return absolute
		}
	}
	return path
}

func extensionShadows(command, installed, searchPath string) []string {
	shadowed := []string{}
	seen := make(map[string]bool)
	own, err := filepath.EvalSymlinks(installed)
	if err == nil {
		own, _ = filepath.Abs(own)
	}
	for directory := range strings.SplitSeq(searchPath, string(os.PathListSeparator)) {
		path := command
		if directory != "" {
			path = directory + string(os.PathSeparator) + command
		}
		if seen[path] || !invoke.IsExecutable(path) {
			continue
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		if target, err = filepath.Abs(target); err != nil || target == own {
			continue
		}
		shadowed = append(shadowed, path)
		seen[path] = true
	}
	return shadowed
}

// extensionRepairArgv is native extension_install_command.rs repair_argv
// (:170-190), shared by the list's hint and the install refusal.
func extensionRepairArgv(product, prefix string, requiresArchive bool) []string {
	argv := []string{flavor.Binary, "extension", "install", product, "--repair", "--yes", "--prefix", prefix}
	if requiresArchive {
		argv = append(argv, "--archive", "<original-archive>", "--manifest", "<matching-manifest>")
	}
	return argv
}
