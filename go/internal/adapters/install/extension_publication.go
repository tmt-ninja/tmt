//go:build darwin || linux

package install

import (
	"context"
	"crypto/sha256"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

type LocalExtensionInstallation struct {
	Executable, Version string
	Skills              []string
}

type LocalExtensionCLIRequired struct {
	Product, Requirement, Running string
}

func (e *LocalExtensionCLIRequired) Error() string {
	return fmt.Sprintf("%s requires tmt %s or newer; running tmt %s. No files were changed.", e.Product, strings.TrimPrefix(e.Requirement, ">="), e.Running)
}

type LocalExtensionSlotConflict struct{ message string }

func (e *LocalExtensionSlotConflict) Error() string { return e.message }

// InstallFreshLocalExtension publishes only an explicitly consented local
// archive into a pristine product slot. Existing releases belong to upgrade
// and repair. The caller owns consent and selection of the install prefix.
func InstallFreshLocalExtension(ctx context.Context, product, prefix, archive, manifest string,
	channel release.NativeChannel, running string) (LocalExtensionInstallation, error) {
	if flavor.Trial {
		return LocalExtensionInstallation{}, ErrTrialInstallation
	}
	if err := ctx.Err(); err != nil {
		return LocalExtensionInstallation{}, err
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return LocalExtensionInstallation{}, errors.New("No official extension artifact supports this platform.")
	}
	if !officialExtension(product) {
		return LocalExtensionInstallation{}, errors.New("Unknown official extension.")
	}
	if prefix == "" {
		return LocalExtensionInstallation{}, errors.New("Installation prefix must not be empty.")
	}
	binary := "tmt-" + product
	if err := requireFreshExtensionSlot(filepath.Join(prefix, "lib", binary, "current"), filepath.Join(prefix, "bin", binary)); err != nil {
		return LocalExtensionInstallation{}, err
	}
	candidate, err := verifyLocalExtensionArchive(product, manifest, archive, target)
	if err != nil {
		return LocalExtensionInstallation{}, err
	}
	if requirement := candidate.requiresCLI; requirement != "" {
		minimum, _ := parseExtensionMinimum(requirement)
		current, valid := parseExtensionVersion(running)
		if !valid || current.compareMinimum(minimum) < 0 {
			return LocalExtensionInstallation{}, &LocalExtensionCLIRequired{Product: product, Requirement: requirement, Running: running}
		}
	}
	version, _ := parseExtensionVersion(candidate.version)
	if channel != release.NativeStable && channel != release.NativeAlpha ||
		channel == release.NativeStable && len(version.pre) != 0 ||
		channel == release.NativeAlpha && (len(version.pre) == 0 || version.pre[0] != "alpha") {
		return LocalExtensionInstallation{}, errors.New("The selected version does not belong to the selected channel.")
	}
	return publishFreshLocalExtension(ctx, product, prefix, channel, candidate)
}

func publishFreshLocalExtension(ctx context.Context, product, prefix string, channel release.NativeChannel,
	candidate localExtensionArchive) (LocalExtensionInstallation, error) {
	var result LocalExtensionInstallation
	if err := ctx.Err(); err != nil {
		return result, err
	}
	absolute, err := filepath.Abs(prefix)
	if err != nil {
		return result, err
	}
	binary := "tmt-" + product
	parentName := filepath.Dir(absolute)
	if err := createNativePrefixAncestors(parentName); err != nil {
		return result, err
	}
	parent, err := os.OpenRoot(parentName)
	if err != nil {
		return result, err
	}
	defer parent.Close()
	selected := filepath.Base(absolute)
	if selected == string(filepath.Separator) {
		selected = "."
	}
	prefixRoot, err := openNativeChildDirectory(parent, selected, 0700)
	if err != nil {
		return result, err
	}
	defer prefixRoot.Close()
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return result, err
	}
	prefixInfo, err := prefixRoot.Stat(".")
	if err != nil {
		return result, err
	}
	if live, err := os.Lstat(canonical); err != nil || !os.SameFile(live, prefixInfo) {
		return result, errNativeReleaseChanged
	}
	lib, err := openNativeChildDirectory(prefixRoot, "lib", 0700)
	if err != nil {
		return result, err
	}
	defer lib.Close()
	bin, err := openNativeChildDirectory(prefixRoot, "bin", 0700)
	if err != nil {
		return result, err
	}
	defer bin.Close()
	root, err := openNativeChildDirectory(lib, binary, 0700)
	if err != nil {
		return result, err
	}
	defer root.Close()
	control, err := root.Open(".")
	if err != nil {
		return result, err
	}
	defer control.Close()
	if _, err := root.Lstat("releases"); errors.Is(err, fs.ErrNotExist) {
		names, err := control.Readdirnames(-1)
		if err != nil {
			return result, err
		}
		for _, name := range names {
			if name != "current" && name != "install.lock" && !strings.HasPrefix(name, ".current-") {
				return result, errors.New("Native installation directory holds files that TMT did not write; refusing to use it.")
			}
		}
	}
	releases, err := openNativeChildDirectory(root, "releases", 0700)
	if err != nil {
		return result, err
	}
	releases.Close()
	lock, err := openNativeInstallLock(control)
	if err != nil {
		return result, err
	}
	defer lock.Close()

	path := filepath.Join(canonical, "bin", binary)
	confirmDirectories := func() error {
		if live, err := os.Lstat(canonical); err != nil || !os.SameFile(live, prefixInfo) {
			return errNativeReleaseChanged
		}
		for _, pinned := range []*os.Root{prefixRoot, lib, bin, root} {
			info, err := pinned.Stat(".")
			if err != nil {
				return err
			}
			live, err := os.Lstat(pinned.Name())
			if err != nil || !live.IsDir() || !os.SameFile(live, info) {
				return errNativeReleaseChanged
			}
		}
		return nil
	}
	confirm := func() error {
		if err := confirmDirectories(); err != nil {
			return err
		}
		return requireFreshExtensionSlot(filepath.Join(canonical, "lib", binary, "current"), path)
	}
	if err := confirm(); err != nil {
		return result, err
	}
	link := filepath.Join("..", "lib", binary, "current", binary)
	finalize := func() error {
		if err := confirmDirectories(); err != nil {
			return err
		}
		if err := bin.Symlink(link, binary); err != nil {
			if !errors.Is(err, fs.ErrExist) {
				return err
			}
			got, err := bin.Readlink(binary)
			if err != nil || got != link {
				return extensionForeignCommand(path)
			}
		}
		return syncNativeDirectory(bin, ".")
	}
	write := func(stage *os.Root, id string) error {
		return writeLocalExtensionStage(ctx, stage, canonical, binary, id, channel, candidate)
	}
	verify := func(stage *os.Root) error {
		directory, err := stage.Open(".")
		if err != nil {
			return err
		}
		defer directory.Close()
		_, err = readExtensionReceipt(directory, canonical, filepath.Base(stage.Name()), product, binary)
		return err
	}
	relative, err := publishNativeStage(ctx, root, control, write, verify, confirm, finalize, nil)
	if relative == "" {
		return result, err
	}
	result = LocalExtensionInstallation{Executable: path, Version: candidate.version, Skills: localExtensionSkills(candidate)}
	return result, err
}

func requireFreshExtensionSlot(current, command string) error {
	if _, err := os.Lstat(command); err == nil {
		binary := filepath.Base(command)
		link, linkErr := os.Readlink(command)
		if linkErr == nil && link == filepath.Join("..", "lib", binary, "current", binary) {
			if _, err := os.Lstat(current); err == nil {
				return &LocalExtensionSlotConflict{"The extension already has an activation. Fresh local installation requires an unused product slot."}
			}
		}
		return extensionForeignCommand(command)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if _, err := os.Lstat(current); err == nil {
		product := strings.TrimPrefix(filepath.Base(command), "tmt-")
		return &LocalExtensionSlotConflict{fmt.Sprintf("%s has an activation but no command link. Finish removal with: %s extension rm %s --yes",
			product, flavor.Binary, product)}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func extensionForeignCommand(path string) error {
	return &LocalExtensionSlotConflict{fmt.Sprintf("Refusing to replace %s. Remove it using its original package manager or choose another prefix.", path)}
}

// The requested prefix leaf must be a real directory. Native permits aliases
// in its ancestors, and syncs the parent of each ancestor it creates.
func createNativePrefixAncestors(path string) error {
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return nil
		}
		return errors.New("Native installation directory is occupied by another entry.")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(path)
	if err := createNativePrefixAncestors(parent); err != nil {
		return err
	}
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	directory, err := os.Open(parent)
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func writeLocalExtensionStage(ctx context.Context, stage *os.Root, prefix, binary, id string, channel release.NativeChannel,
	candidate localExtensionArchive) error {
	receipt := struct {
		nativeInstallReceipt
		RequiresCLI string `json:"requires_cli,omitempty"`
	}{
		nativeInstallReceipt: nativeInstallReceipt{
			SchemaVersion: 1, ReleaseID: id, Prefix: prefix, Version: candidate.version, Channel: channel,
			PinnedVersion: jsontext.Value("null"), Archive: candidate.name, ArchiveSHA256: candidate.digest,
			Target: candidate.target, FileSHA256: make(map[string]string, len(candidate.files)), Source: jsontext.Value(`"local-archive"`),
		},
		RequiresCLI: candidate.requiresCLI,
	}
	order := extensionRequiredFiles(binary)
	if _, declared := candidate.files[extensionUsesFile]; declared {
		order = append(order, extensionUsesFile)
	}
	for _, name := range slices.Sorted(maps.Keys(candidate.files)) {
		if strings.Contains(name, "/") {
			order = append(order, name)
		}
	}
	for _, name := range order {
		if err := ctx.Err(); err != nil {
			return err
		}
		if directory := filepath.Dir(name); directory != "." {
			if err := stage.MkdirAll(directory, 0755); err != nil {
				return err
			}
		}
		file := candidate.files[name]
		mode := fs.FileMode(0644)
		if name == binary {
			mode = 0755
		}
		if err := writeStagedNativeFile(stage, name, file.body, mode); err != nil {
			return err
		}
		receipt.FileSHA256[name] = fmt.Sprintf("%x", sha256.Sum256(file.body))
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	return writeStagedNativeFile(stage, nativeReceiptName, body, 0600)
}

func localExtensionSkills(candidate localExtensionArchive) []string {
	names := []string{}
	for path := range candidate.files {
		rest, ok := strings.CutPrefix(path, "skills/")
		if name, file, found := strings.Cut(rest, "/"); ok && found && file == "SKILL.md" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}
