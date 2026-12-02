package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/interrupt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func init() {
	if !flavor.NativeCompatible {
		return
	}
	command := grammar.child("__native-install")
	command.summary = "Internal offline native installation"
	command.options = []string{"handoff-version", "probe", "product", "archive", "manifest", "prefix", "channel", "pin", "unpin"}
	// Native grammar/installation.rs native_install().
	clapConstraints["__native-install"] = clapRules{
		unless: [][2]string{{"archive", "handoff-version"}, {"manifest", "handoff-version"},
			{"prefix", "handoff-version"}, {"channel", "handoff-version"}},
		requires: map[string][]string{"probe": {"handoff-version"}},
		conflicts: map[string][]string{
			"handoff-version": {"archive", "manifest", "prefix", "channel", "pin", "unpin", "product"},
			"pin":             {"unpin"},
		},
		values: map[string][]string{
			"handoff-version": {"1", "2", "3", "4"},
			"product":         {"cli", "ops", "remote", "colab", "digest"},
		},
	}
	schema := grammar.child("__native-schema")
	schema.summary = "Internal compiled application-schema export"
	schema.options = []string{"source-sha"}
	options = append(options,
		optionSpec{name: "source-sha", value: true, help: "Exact lowercase source SHA"},
		optionSpec{name: "handoff-version", value: true, help: "Installer handoff protocol"},
		optionSpec{name: "probe", help: "Report handoff capability without installing"},
		optionSpec{name: "product", value: true, help: "Product to install"},
		optionSpec{name: "pin", help: "Pin the installed version"},
	)
}

type nativeHandoffResult struct {
	Protocol     int                                `json:"protocol"`
	Installation *install.NativeHandoffInstallation `json:"installation"`
	Error        *string                            `json:"error"`
}

func (app application) runNativeHandoff(ctx context.Context, inv invocation, stdout, stderr io.Writer) int {
	if flavor.Trial {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_TRIAL_REFUSED", install.ErrTrialInstallation.Error(), 1), inv.json)
	}
	if !inv.has("handoff-version") {
		// NOT PORTED: native's direct offline installation (--archive,
		// --manifest, --prefix, --channel); only the installer handoff is.
		return publish(stdout, stderr, bindingFailure("NOT_PORTED", "Command '__native-install' without --handoff-version is not yet ported.", 2), inv.json)
	}
	if inv.options["handoff-version"] != strconv.Itoa(install.NativeHandoffVersion) {
		return publish(stdout, stderr, bindingFailure("USAGE_ERROR", "Unsupported native installer handoff.", 1), inv.json)
	}
	if !inv.json {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED", "Installer handoff requires --json.", 1), false)
	}
	if inv.has("probe") {
		return writeNativeHandoffJSON(stdout, stderr, map[string]int{"protocol": install.NativeHandoffVersion}, 0)
	}
	if app.stdin == nil {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED", "Could not read installer handoff input.", 1), true)
	}
	input, err := process.ReadInputStdin(app.stdin, install.NativeHandoffLimit)
	if err != nil {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED", err.Error(), 1), true)
	}
	if len(input) > install.NativeHandoffLimit {
		return publish(stdout, stderr, bindingFailure("NATIVE_INSTALL_FAILED", "Installer handoff exceeds its bound.", 1), true)
	}
	ctx, stop := interrupt.NotifyTermination(ctx)
	defer stop()
	installation, err := install.InstallNativeHandoff(ctx, input)
	status := 0
	result := nativeHandoffResult{Protocol: install.NativeHandoffVersion, Installation: installation}
	if err != nil {
		message := err.Error()
		result.Error = &message
		status = 1
	}
	return writeNativeHandoffJSON(stdout, stderr, result, status)
}

func writeNativeHandoffJSON(stdout, stderr io.Writer, value any, status int) int {
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		_, _ = fmt.Fprintln(stderr, "error: Could not write installer handoff report.")
		return 1
	}
	return status
}

func nativeSchemaUsage(inv invocation) string {
	var missing []string
	if !inv.json {
		missing = append(missing, "--json")
	}
	if source, ok := inv.options["source-sha"]; !ok {
		missing = append(missing, "--source-sha <source-sha>")
	} else if len(source) != 40 || strings.IndexFunc(source, func(ch rune) bool {
		return !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'f')
	}) >= 0 {
		return fmt.Sprintf("error: invalid value '%s' for '--source-sha <source-sha>': Select an exact lowercase source SHA.\n", source)
	}
	if len(missing) != 0 {
		return "error: the following required arguments were not provided:\n  " +
			strings.Join(missing, "\n  ") + "\n\nUsage: tmt __native-schema --json --source-sha <source-sha>\n"
	}
	return ""
}

func runNativeSchemaExport(inv invocation, stdout, stderr io.Writer) int {
	if !flavor.NativeCompatible || flavor.Trial {
		return publish(stdout, stderr, bindingFailure("NATIVE_SCHEMA_EXPORT_FAILED",
			"Compiled schema export requires a non-trial native-compatible build.", 1), inv.json)
	}
	files, err := storage.CompiledSchemaSources()
	if err != nil || len(files) == 0 || len(files) > 256 {
		message := "Invalid PR application-schema evidence."
		if err != nil {
			message = err.Error()
		}
		return publish(stdout, stderr, bindingFailure("NATIVE_SCHEMA_EXPORT_FAILED", message, 1), inv.json)
	}
	type database struct {
		Domain  string `json:"domain"`
		Version int    `json:"version"`
	}
	record := struct {
		SchemaVersion int                            `json:"schema_version"`
		Product       string                         `json:"product"`
		SourceSHA     string                         `json:"source_sha"`
		Databases     [1]database                    `json:"databases"`
		SourceFiles   []storage.CompiledSchemaSource `json:"source_files"`
	}{
		SchemaVersion: 1, Product: "cli", SourceSHA: inv.options["source-sha"],
		Databases: [1]database{{Domain: "tmt-core-db", Version: storage.SchemaVersion}}, SourceFiles: files,
	}
	if err := json.NewEncoder(stdout).Encode(record); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}
