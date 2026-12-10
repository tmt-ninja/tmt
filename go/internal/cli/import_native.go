package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// import-native is Go-only and exists in the isolated build alone: the
// nativecompat build already reads the native root, and there `tmt
// import-native` stays native's unknown command (or a tmt-import-native
// extension).
const importNativeHelp = "Copy the native TMT store and hook queue into this tmt-go root\n\n" +
	"\x1b[1mUsage:\x1b[0m \x1b[1mtmt-go import-native\x1b[0m [OPTIONS] [source]\n\n" +
	"\x1b[1mArguments:\x1b[0m\n" +
	"  [source]  Native TMT root (default: TMT_HOME, else $XDG_CONFIG_HOME/tmt, else ~/.config/tmt)\n\n" +
	"\x1b[1mOptions:\x1b[0m\n" +
	"      \x1b[1m--json\x1b[0m     Output one JSON document\n" +
	"      \x1b[1m--replace\x1b[0m  Replace this root's store, keeping the former files beside it\n" +
	"  \x1b[1m-h\x1b[0m, \x1b[1m--help\x1b[0m     Print help\n\n" +
	"\x1b[1mDetails:\x1b[0m\n" +
	"  Copies only tmt.db and hook-writes.db, read-only, through SQLite's online backup, and only when the native schema equals this tmt-go's. Nothing in the native root is changed.\n" +
	"  Each imported member whose tmux pane still runs its recorded agent is then bound to that pane as tmt-go add binds it, so tmt-go talk reaches it and its reply lands here. A member whose pane is gone, whose pane runs another process, or that is enrolled in a native message channel stays with native; the output names each and why.\n" +
	"  Known limit: an adopted agent's hooks still call native tmt, so its turn end, idle and Digest state update only in native.\n"

func init() {
	if flavor.NativeCompatible {
		return
	}
	options = append(options, optionSpec{name: "replace", help: "Replace this root's store, keeping the former files beside it"})
	grammar.children = append(grammar.children, commandSpec{
		name: "import-native", summary: "Copy the native TMT store and hook queue into this tmt-go root",
		operands: []operandSpec{optional("source")}, options: []string{"replace"},
	})
	helpPages["import-native"] = importNativeHelp
}

type importNativeReport struct {
	storage.ImportResult
	Members []importedMember `json:"members"`
}

func (r importNativeReport) HumanStream() output.Stream { return output.Stdout }
func (r importNativeReport) ExitStatus() int            { return 0 }
func (r importNativeReport) JSON() any                  { return r }

func (r importNativeReport) Human(w io.Writer) error {
	lines := []string{fmt.Sprintf("Imported the native store (schema %d) from %s into %s: %d identities, %d requests.",
		r.SchemaVersion, r.Source, r.Destination, r.Identities, r.Requests)}
	for _, file := range []storage.ImportFile{r.Store, r.HookQueue} {
		line := fmt.Sprintf("  %s -> %s (%d bytes)", file.Source, file.Destination, file.Bytes)
		if file.Kept != "" {
			line += "; the former file is kept as " + file.Kept
		}
		lines = append(lines, line)
	}
	for _, member := range r.Members {
		if member.Adopted {
			lines = append(lines, fmt.Sprintf("  %s: adopted in pane %s", member.Name, member.Pane))
		} else {
			lines = append(lines, fmt.Sprintf("  %s: not adopted: %s", member.Name, member.Reason))
		}
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	return nil
}

func runImportNative(ctx context.Context, root home.Root, userHome string, inv invocation) output.Report {
	source := home.NativeRoot(invoke.LookupEnv, userHome)
	if len(inv.operands) > 0 {
		source = inv.operands[0]
	}
	source, err := filepath.Abs(source)
	if err != nil {
		return bindingFailure("IMPORT_NATIVE_FAILED", err.Error(), 1)
	}
	result, err := storage.ImportNativeStore(ctx, source, root, inv.has("replace"), time.Now())
	var schema *storage.ImportSchemaError
	switch {
	case err == nil:
		members, err := adoptImportedBindings(ctx, root, source)
		if err != nil {
			return bindingFailure("IMPORT_NATIVE_FAILED", "The native store was imported, but adopting its live members failed: "+err.Error()+"; rerun with --replace", 1)
		}
		return importNativeReport{result, members}
	case errors.Is(err, storage.ErrImportExists):
		return bindingFailure("IMPORT_NATIVE_EXISTS", root.Dir+" already has a tmt-go store; rerun with --replace to replace it (the former files are kept beside it)", 1)
	case errors.Is(err, storage.ErrImportBusy):
		return bindingFailure("IMPORT_NATIVE_BUSY", "Another tmt-go process holds "+root.Database+"; stop it and rerun", 1)
	case errors.As(err, &schema):
		return bindingFailure("IMPORT_NATIVE_SCHEMA", schema.Error(), 1)
	default:
		return bindingFailure("IMPORT_NATIVE_FAILED", err.Error(), 1)
	}
}
