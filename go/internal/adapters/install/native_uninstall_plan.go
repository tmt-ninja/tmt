package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type NativeUninstallEntry struct {
	Path string
	Kind string
}

type NativeUninstallKeep struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// NativeUninstallPlan keeps the discovered release and root evidence for
// rereading at the confirmation boundary.
type NativeUninstallPlan struct {
	Entries    []NativeUninstallEntry
	Kept       []NativeUninstallKeep
	Data       string
	DataExists bool

	prefix       string
	installation *NativeInstallation
	dataInfo     fs.FileInfo
}

func PlanNativeUninstall(executable, requestedPrefix, userHome string, root home.Root, purge bool) (NativeUninstallPlan, error) {
	plan := NativeUninstallPlan{Data: root.Dir, Entries: []NativeUninstallEntry{}, Kept: []NativeUninstallKeep{}}
	current, currentErr := ReadNativeInstallation(executable)
	var prefix string
	switch {
	case requestedPrefix != "":
		prefix = requestedPrefix
	case currentErr == nil:
		prefix = current.receipt.Prefix
	default:
		prefix = filepath.Join(userHome, ".local")
	}
	absolute, err := filepath.Abs(prefix)
	if err != nil {
		return plan, err
	}
	if info, err := os.Lstat(absolute); err == nil {
		if !info.IsDir() {
			return plan, errors.New("Installation prefix must be a real directory.")
		}
		absolute, err = filepath.EvalSymlinks(absolute)
		if err != nil {
			return plan, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return plan, err
	}
	plan.prefix = absolute

	launcher := filepath.Join(absolute, "bin", flavor.Binary)
	namespace := filepath.Join(absolute, "lib", flavor.Binary)
	managed, managedErr := ReadNativeInstallation(filepath.Join(namespace, "current", flavor.Binary))
	if managedErr == nil {
		if managed.receipt.Prefix != absolute {
			return plan, errors.New("The uninstall prefix does not own the selected managed release.")
		}
		plan.installation = &managed
		if _, err := os.Lstat(launcher); err == nil {
			plan.Entries = append(plan.Entries, NativeUninstallEntry{Path: managed.Launcher(), Kind: "command"})
		} else if !errors.Is(err, fs.ErrNotExist) {
			return plan, err
		}
		plan.Entries = append(plan.Entries, NativeUninstallEntry{Path: managed.root, Kind: "files"})
	} else {
		if _, err := os.Lstat(namespace); err == nil {
			return plan, managedErr
		} else if !errors.Is(err, fs.ErrNotExist) {
			return plan, err
		}
		if _, err := os.Lstat(launcher); err == nil {
			plan.Kept = append(plan.Kept, NativeUninstallKeep{Path: launcher, Reason: "it is not TMT's command"})
		} else if !errors.Is(err, fs.ErrNotExist) {
			return plan, err
		}
	}

	info, err := os.Lstat(root.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return plan, nil
	}
	if err != nil {
		return plan, err
	}
	plan.DataExists = info.IsDir()
	if !purge {
		return plan, nil
	}
	if flavor.NativeCompatible {
		return plan, errors.New("Data purge for the native-compatible installation is unavailable.")
	}
	if !info.IsDir() || filepath.Base(root.Dir) != flavor.Binary {
		return plan, fmt.Errorf("%s is not TMT's data directory; it was not deleted.", root.Dir)
	}
	actualData, err := filepath.EvalSymlinks(root.Dir)
	if err != nil {
		return plan, err
	}
	if plan.installation != nil && (pathContains(actualData, plan.installation.root) || pathContains(plan.installation.root, actualData)) {
		return plan, errors.New("The data directory overlaps the managed release.")
	}
	plan.dataInfo = info
	plan.Entries = append(plan.Entries, NativeUninstallEntry{Path: root.Dir, Kind: "data"})
	return plan, nil
}

func pathContains(parent, child string) bool {
	relative, err := filepath.Rel(parent, child)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}
