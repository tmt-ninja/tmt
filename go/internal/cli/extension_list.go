package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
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
	{name: "colab", description: "Add browser spaces; needs remote", explore: "Explore browser spaces", dependencies: []string{"remote"}},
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
	notes        []string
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
	table := clistyle.NewTable(clistyle.ColumnName, clistyle.ColumnDetail)
	userHome, _ := invoke.UserHomeDir()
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
		table.AddRow(clistyle.Cell{Text: row.Name}, clistyle.Cell{Text: status})
		for _, note := range row.notes {
			table.AddRow(clistyle.Cell{}, clistyle.Cell{Text: note, Token: clistyle.TokenDim})
		}
		for _, path := range row.ShadowedBy {
			table.AddRow(clistyle.Cell{}, clistyle.Cell{
				Text: "shadowed on PATH by " + clistyle.HomePath(path, userHome), Token: clistyle.TokenDim,
			})
		}
	}
	count := len(r.Extensions)
	return clistyle.WriteList(w, outputTerminal(w), []clistyle.ListSection{{Title: "extensions", Count: &count, Rows: table}})
}

func listExtensions(inv invocation, searchPath string) output.Report {
	if inv.has("check") {
		// NOT PORTED (CLI-40): Official release checking.
		return bindingUnavailable("extension ls --check")
	}
	userHome, err := invoke.UserHomeDir()
	if err != nil && !inv.has("prefix") {
		return bindingFailure("EXTENSION_INSTALL_FAILED", "Cannot determine the native installation home directory.", 1)
	}
	defaultPrefix := filepath.Join(userHome, ".local")
	prefix := defaultPrefix
	if inv.has("prefix") {
		prefix = inv.options["prefix"]
	}
	prefixArg := ""
	if userHome != "" && canonicalExtensionPath(prefix) != canonicalExtensionPath(defaultPrefix) {
		prefixArg = prefix
	}
	report := extensionListReport{}
	var recovery, uses, installs []extensionAction
	if agent := install.DetectedGuidanceAgent(searchPath); agent != "" {
		uses = append(uses, extensionAction{"run-agent", "use", []string{flavor.Binary, "run", agent}, "Start an agent with TMT"})
	} else {
		uses = append(uses, extensionAction{"setup", "use", []string{flavor.Binary, "setup"}, "Set up agents and optional features"})
	}
	for _, product := range officialExtensions {
		installation := install.ReadExtensionInstallation(prefix, product.name, Version)
		command := "tmt-" + product.name
		path := filepath.Join(prefix, "bin", command)
		row := extensionListRow{
			Name: product.name, Official: true, Installed: installation.Version != nil,
			Missing: installation.Missing, Version: installation.Version, Channel: installation.Channel, Pinned: installation.Pinned,
			Dependencies: append([]string{}, product.dependencies...), Commands: []string{command},
			ShadowedBy: extensionShadows(command, path, searchPath), Status: installation.Status, Detail: installation.Detail, CLI: installation.CLI,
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
			row.Hint = "move or remove " + install.ExtensionCommandWord(path) + ", then install the managed one with: " + extensionCommand(invocation)
			row.notes = append(row.notes, row.Hint)
		case "repairRequired":
			row.Path = path
			repair := []string{flavor.Binary, "extension", "install", product.name, "--repair", "--yes", "--prefix", installation.Repair.Prefix}
			if installation.Repair.RequiresArchive {
				repair = append(repair, "--archive", "<original-archive>", "--manifest", "<matching-manifest>")
			}
			row.Hint = "repair this release with: " + extensionCommand(repair)
			row.notes = append(row.notes, row.Hint)
			recovery = append(recovery, extensionAction{"repair-" + product.name, "repair", repair, "Repair this release"})
		case "invalid":
			row.Path = path
			row.Hint = "remove its commands with: " + extensionCommand(removal) + ", then reinstall it"
			row.notes = append(row.notes, row.Hint)
			recovery = append(recovery, extensionAction{"repair-" + product.name, "repair", removal, "Remove invalid commands before reinstalling"})
		}
		if row.Missing && len(row.ShadowedBy) == 0 {
			args := []string{flavor.Binary, "extension", "install", product.name, "--yes"}
			if prefixArg != "" {
				args = append(args, "--prefix", prefixArg)
			}
			installs = append(installs, extensionAction{"install-" + product.name, "install", args, product.description})
		} else if row.Status == "" || row.Status == "unmanaged" {
			uses = appendExtensionAction(uses, extensionAction{"upgrade", "use", []string{flavor.Binary, "upgrade"}, "Review available updates"})
			uses = append(uses, extensionAction{"help-" + product.name, "use", []string{flavor.Binary, product.name, "--help"}, product.explore})
		}
		report.Extensions = append(report.Extensions, row)
	}
	report.Guidance.Actions = append(append(recovery, uses[:min(len(uses), 5)]...), installs...)
	return report
}

func appendExtensionAction(actions []extensionAction, next extensionAction) []extensionAction {
	if slices.ContainsFunc(actions, func(prior extensionAction) bool { return slices.Equal(prior.Args, next.Args) }) {
		return actions
	}
	return append(actions, next)
}

func extensionCommand(argv []string) string {
	words := make([]string, len(argv))
	for i, word := range argv {
		words[i] = install.ExtensionCommandWord(word)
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
