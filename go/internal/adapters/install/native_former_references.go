package install

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const nativeFormerSettingsLimit = 4 << 20

type NativeFormerReferences struct {
	FormerRoot   string
	CommandLinks []string
	HookSettings []string
}

// ReadNativeFormerReferences observes the retained namespace beside a verified
// current installation. No former namespace yields nil.
func ReadNativeFormerReferences(active string) (*NativeFormerReferences, error) {
	if !flavor.NativeCompatible || flavor.Trial {
		return nil, nil
	}
	current, err := InspectNativeInstallation(active)
	if err != nil {
		return nil, err
	}
	if current.RequiresLayoutMove() {
		return nil, nil
	}
	prefix := current.receipt.Prefix
	formerRoot := filepath.Join(prefix, "lib", "tmux-team")
	info, err := os.Lstat(formerRoot)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errNativeUpgradeUnmanaged
	}
	settings, err := nativeFormerSettings()
	if err != nil {
		return nil, err
	}
	audit, err := auditNativeFormerReferences(prefix, formerRoot, settings)
	if err != nil {
		return nil, err
	}
	slices.Sort(audit.CommandLinks)
	return audit, nil
}

func nativeFormerSettings() ([]string, error) {
	userHome, err := invoke.UserHomeDir()
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	providers, _ := providerGuidanceTargets(userHome, cwd, invoke.Getenv)
	var settings []string
	for _, provider := range providers {
		if provider.settings != "" {
			settings = append(settings, provider.settings)
		}
	}
	return settings, nil
}

// NativeFormerPrefixHint reports a retained rollback layout after a later upgrade.
func NativeFormerPrefixHint(active string) string {
	if !flavor.NativeCompatible || flavor.Trial {
		return ""
	}
	current, err := InspectNativeInstallation(active)
	if err != nil || current.RequiresLayoutMove() {
		return ""
	}
	former := filepath.Join(current.receipt.Prefix, "lib", "tmux-team")
	if _, err := os.Lstat(former); err != nil {
		return ""
	}
	settings, err := nativeFormerSettings()
	if err == nil {
		audit, err := auditNativeFormerReferences(current.receipt.Prefix, former, settings)
		if err == nil {
			if blockers := audit.blockers(); len(blockers) != 0 {
				return fmt.Sprintf("The previous installation at %s is kept because %s still points into it. The next upgrade removes it once nothing does.",
					former, strings.Join(blockers, " and "))
			}
		}
	}
	return fmt.Sprintf("The previous installation at %s could not be removed. Remove it by hand when you no longer need to roll back.", former)
}

func (audit *NativeFormerReferences) blockers() []string {
	out := make([]string, 0, len(audit.CommandLinks)+len(audit.HookSettings))
	for _, path := range audit.CommandLinks {
		out = append(out, "the command link "+path)
	}
	for _, path := range audit.HookSettings {
		out = append(out, "the hook settings "+path)
	}
	return out
}

// Native former_prefix.rs::blockers compares normalized link destinations and
// looks for the literal former prefix in the bounded raw settings bytes.
func auditNativeFormerReferences(prefix, formerRoot string, settings []string) (*NativeFormerReferences, error) {
	audit := &NativeFormerReferences{FormerRoot: formerRoot, CommandLinks: []string{}, HookSettings: []string{}}
	binPath := filepath.Join(prefix, "bin")
	bin, err := os.OpenRoot(binPath)
	if err != nil {
		return nil, err
	}
	defer bin.Close()
	directory, err := bin.Open(".")
	if err != nil {
		return nil, err
	}
	defer directory.Close()
	if err := confirmNativeDirectory(directory, binPath); err != nil {
		return nil, err
	}
	for {
		entries, readErr := directory.ReadDir(64)
		for _, entry := range entries {
			if entry.Type()&os.ModeSymlink == 0 {
				continue
			}
			target, err := bin.Readlink(entry.Name())
			if err != nil {
				return nil, err
			}
			relative, err := filepath.Rel(formerRoot, absoluteFrom(binPath, target))
			if err != nil {
				return nil, err
			}
			if relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
				audit.CommandLinks = append(audit.CommandLinks, filepath.Join(binPath, entry.Name()))
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	for _, path := range settings {
		pointsIntoFormer, err := nativeSettingsReference(path, []byte(formerRoot))
		if err != nil {
			return nil, fmt.Errorf("audit hook settings %s: %w", path, err)
		}
		if pointsIntoFormer {
			audit.HookSettings = append(audit.HookSettings, path)
		}
	}
	return audit, nil
}

func nativeSettingsReference(path string, formerRoot []byte) (bool, error) {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errors.New("hook settings must be a regular file")
	}
	body, err := io.ReadAll(io.LimitReader(file, nativeFormerSettingsLimit))
	if err != nil {
		return false, err
	}
	return bytes.Contains(body, formerRoot), nil
}
