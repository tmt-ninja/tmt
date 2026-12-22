package install

import (
	"crypto/rand"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const intentName = "skill-installations.json"
const intentLimit = 1 << 20
const targetLimit = 4096

type GuidePublication struct {
	Skill         string   `json:"skill"`
	Target        string   `json:"target"`
	Changed       bool     `json:"changed"`
	Agent         string   `json:"agent,omitempty"`
	LegacyBackups []string `json:"legacyBackups,omitempty"`
}

type GuidanceReport struct {
	Installed  []GuidePublication `json:"installed"`
	Warnings   []string           `json:"warnings,omitempty"`
	PickerHint string             `json:"pickerHint,omitempty"`
}

type guideIntent struct {
	Version uint8    `json:"version"`
	Targets []string `json:"targets"`
}

// publicationLockHeld is native file_lock.rs exclusive (:25-29) refusing a
// lock another process holds; every lock it takes says this sentence, with
// the errno text as native prints it (sys.FlockErrorText is its one source).
func publicationLockHeld() string {
	return "Cannot acquire publication lock; another installer may be running: " + sys.FlockContentionText()
}

var invalidIntent = errors.New("Invalid or oversized skill installation manifest; preserve it for inspection.")

// InstallGuidance publishes the bundled names beneath one explicitly selected
// skills directory. The persistent registry records intent, never authority.
func InstallGuidance(root home.Root, directory string) (GuidanceReport, error) {
	return installGuidance(root, directory, false)
}

// InstallPrivateGuidance publishes only into an explicitly selected subdirectory
// of the isolated state root. It does not walk former shared targets.
func InstallPrivateGuidance(root home.Root, directory string) (GuidanceReport, error) {
	return installGuidance(root, directory, true)
}

func installGuidance(root home.Root, directory string, private bool) (GuidanceReport, error) {
	if directory == "" {
		return GuidanceReport{}, errors.New("Skill installation failed: Use a non-empty --dir without a provider or all.")
	}
	return publishGuidance(root, []guidanceTarget{{directory: directory}}, false, private)
}

type guidanceTarget struct {
	agent             string
	directory         string
	formerDirectories []string
	legacy            []string
}

type checkedGuidanceTarget struct {
	guidanceTarget
	actual          string
	privateRelative string
}

func publishGuidance(root home.Root, selected []guidanceTarget, force, private bool) (report GuidanceReport, err error) {
	defer func() {
		if err != nil {
			message := "Skill installation failed: " + err.Error()
			for _, item := range report.Installed {
				message += "; installed target: " + item.Target
				for _, backup := range item.LegacyBackups {
					message += "; recoverable backup: " + backup
				}
			}
			err = errors.New(message)
		}
	}()
	if !filepath.IsAbs(root.Dir) {
		return report, errors.New("The skill installation root must be absolute.")
	}
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return report, err
	}
	if private {
		if err := guardPrivateGuidanceRoot(global); err != nil {
			return report, err
		}
	}
	source, err := resolveExistingAncestors(filepath.Join(global, "skill-assets"))
	if err != nil {
		return report, err
	}
	names := skills.Names()
	directories := make([]checkedGuidanceTarget, 0, len(selected))
	targets := make([]string, 0, len(selected)*len(names))
	for _, selection := range selected {
		targetDir, err := filepath.Abs(selection.directory)
		if err != nil {
			return report, err
		}
		actualDir, err := resolveExistingAncestors(targetDir)
		if err != nil {
			return report, err
		}
		var privateRelative string
		if private {
			if actualDir == global || !containsPath(global, actualDir) {
				return report, errors.New("Choose a --dir inside the isolated data root.")
			}
			privateRelative, err = filepath.Rel(global, actualDir)
			if err != nil {
				return report, err
			}
		}
		for _, name := range names {
			target := filepath.Join(actualDir, name)
			if !utf8.ValidString(targetDir) || containsPath(target, source) || containsPath(source, target) {
				return report, fmt.Errorf("Skill target overlaps bundled source: %s", filepath.Join(targetDir, name))
			}
			if err := installFileLeaf(target); err != nil {
				return report, err
			}
			targets = append(targets, filepath.Join(targetDir, name))
		}
		selection.directory = targetDir
		directories = append(directories, checkedGuidanceTarget{guidanceTarget: selection, actual: actualDir, privateRelative: privateRelative})
	}
	err = withSkillInstallLock(global, func(state *os.Root, stateDir *os.File) error {
		intent, err := readGuideIntent(stateDir)
		if err != nil {
			return err
		}
		generation, err := skills.Install(home.Root{Dir: global})
		if err != nil {
			return err
		}
		if !private {
			intent, err = retireFormerGuidance(state, home.Root{Dir: global}, source, generation, intent, directories, &report)
			if err != nil {
				return err
			}
		}
		if err := rememberGuideIntent(state, intent, targets); err != nil {
			return err
		}
		for _, directory := range directories {
			if err := publishGuidanceDirectory(state, &report, directory, generation, source, names, force); err != nil {
				return err
			}
		}
		return nil
	})
	return report, err
}

// An explicit state override must not turn a native install or agent path into
// an isolated skill anchor. This check resolves paths without reading settings.
func guardPrivateGuidanceRoot(global string) error {
	userHome, err := processHome()
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	// A command run inside a TMT profile inherits that profile's provider
	// root. It is part of this data root, not a shared installation.
	profiles := filepath.Join(global, home.ProfilesDirectory)
	providers, shared := providerGuidanceTargets(userHome, cwd, func(name string) string {
		value := invoke.Getenv(name)
		if resolved, err := resolveExistingAncestors(value); value != "" && err == nil && containsPath(profiles, resolved) {
			return ""
		}
		return value
	})
	protected := []string{
		filepath.Join(userHome, ".local", "bin"), filepath.Join(userHome, ".local", "lib"),
		filepath.Join(userHome, ".claude"), filepath.Join(userHome, ".codex"),
		filepath.Join(userHome, ".gemini"), filepath.Join(userHome, ".pi"), shared,
	}
	for _, provider := range providers {
		protected = append(protected, provider.config...)
		protected = append(protected, provider.directory)
	}
	if herdr := herdrConfigPath(invoke.LookupEnv); filepath.IsAbs(herdr) {
		protected = append(protected, filepath.Dir(herdr))
	}
	for _, path := range protected {
		resolved, err := resolveExistingAncestors(path)
		if err != nil {
			return err
		}
		if containsPath(resolved, global) || containsPath(global, resolved) {
			return errors.New("The isolated skill root overlaps a shared installation directory.")
		}
	}
	return nil
}

func withSkillInstallLock(global string, work func(*os.Root, *os.File) error) (err error) {
	if err := os.MkdirAll(global, 0700); err != nil {
		return err
	}
	state, err := os.OpenRoot(global)
	if err != nil {
		return err
	}
	defer state.Close()
	stateDir, err := state.Open(".")
	if err != nil {
		return err
	}
	defer stateDir.Close()
	// Native files.rs lock over file_lock.rs exclusive: every refusal of the
	// lock carries this prefix and the cause in native's words.
	const refusal = "Cannot acquire the skill installation lock: "
	lock, err := sys.OpenEntryNoFollow(stateDir, "skill-install.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return errors.New(refusal + sys.IOErrorText(err))
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	info, err := lock.Stat()
	if err != nil {
		return errors.New(refusal + sys.IOErrorText(err))
	}
	if !info.Mode().IsRegular() {
		return errors.New(refusal + "Publication lock is not a regular file.")
	}
	// Go only: native has no owner check (PORTING CLI-37).
	if !sys.FileOwnedByEffectiveUser(info) {
		return errors.New("Invalid skill installation lock.")
	}
	if err := takePublicationLock(lock); err != nil {
		return errors.New(refusal + err.Error())
	}
	return work(state, stateDir)
}

func publishGuidanceDirectory(state *os.Root, report *GuidanceReport, directory checkedGuidanceTarget, generation, sourceRoot string, names []string, force bool) error {
	var destination *os.Root
	var err error
	if directory.privateRelative != "" {
		// Keep creation and publication beneath the already-open isolated
		// state directory even if a path component changes after planning.
		if err := state.MkdirAll(directory.privateRelative, 0755); err != nil {
			return err
		}
		destination, err = state.OpenRoot(directory.privateRelative)
	} else {
		if err := os.MkdirAll(directory.actual, 0755); err != nil {
			return err
		}
		destination, err = os.OpenRoot(directory.actual)
	}
	if err != nil {
		return err
	}
	defer destination.Close()
	for _, name := range names {
		if err := installFileLeaf(filepath.Join(directory.actual, name)); err != nil {
			return err
		}
		target := filepath.Join(directory.directory, name)
		changed, err := publishGuide(destination, name, filepath.Join(generation, name), replaceGuideDirectory)
		if err != nil {
			return fmt.Errorf("Could not publish skill at %s: %w", target, skillCause(err))
		}
		if prior := slices.IndexFunc(report.Installed, func(item GuidePublication) bool {
			return item.Agent == "" && item.Target == target
		}); prior >= 0 {
			changed = changed || report.Installed[prior].Changed
			report.Installed = slices.Delete(report.Installed, prior, prior+1)
		}
		report.Installed = append(report.Installed, GuidePublication{
			Skill: name, Target: target, Changed: changed, Agent: directory.agent,
		})
		if name == names[0] {
			if err := keepOrBackUpLegacy(report, directory, sourceRoot, force); err != nil {
				return err
			}
		}
	}
	return nil
}

// IsolatedExtensionPrefix admits an explicit prefix outside the native
// installation, including aliases through existing parents of missing paths.
func IsolatedExtensionPrefix(requested, native string) (string, error) {
	requested, err := filepath.Abs(requested)
	if err != nil {
		return "", err
	}
	const refusal = "Choose an explicit --prefix outside the native installation."
	if containsPath(native, requested) || containsPath(requested, native) {
		return "", errors.New(refusal)
	}
	prefix, err := resolveExistingAncestors(requested)
	if err != nil {
		return "", err
	}
	actualNative, err := resolveExistingAncestors(native)
	if err != nil {
		return "", err
	}
	if containsPath(actualNative, prefix) || containsPath(prefix, actualNative) ||
		containsPath(native, prefix) || containsPath(prefix, native) {
		return "", errors.New(refusal)
	}
	return prefix, nil
}

func resolveExistingAncestors(path string) (string, error) {
	var suffix []string
	for path != "" {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			slices.Reverse(suffix)
			return filepath.Join(append([]string{resolved}, suffix...)...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(path) == path {
			return "", err
		}
		suffix = append(suffix, filepath.Base(path))
		path = filepath.Dir(path)
	}
	return "", os.ErrInvalid
}

func containsPath(parent, path string) bool {
	rel, err := filepath.Rel(parent, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// replacesOccupiedSkillTargets is the one seam for a skill target that holds
// something else. The merged build publishes over it like native files.rs
// replace_link, in install and in refresh (owner decision 2026-12-05, merged
// build only). The standalone flavor and the trial, which runs on the real
// root before the merge, preserve it and report it (PORTING CLI-37).
func replacesOccupiedSkillTargets() bool {
	return flavor.NativeCompatible && !flavor.Trial
}

// installFileLeaf is install's rule for a regular file, or a link to one, at
// a skill target.
func installFileLeaf(target string) error {
	if replacesOccupiedSkillTargets() {
		return nil
	}
	return rejectExecutableTarget(target)
}

// A skills directory cannot be used to replace an executable leaf or a link
// to one. Check only metadata of a link target, then publish the selected leaf.
func rejectExecutableTarget(target string) error {
	info, err := os.Stat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		return fmt.Errorf("Skill target is a file, not a skills directory entry: %s", target)
	}
	return nil
}

func readGuideIntent(dir *os.File) ([]string, error) {
	file, err := sys.OpenEntryNoFollow(dir, intentName, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, invalidIntent
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) {
		return nil, invalidIntent
	}
	body, err := io.ReadAll(io.LimitReader(file, intentLimit+1))
	var intent guideIntent
	if err != nil || len(body) > intentLimit || json.Unmarshal(body, &intent, json.RejectUnknownMembers(true)) != nil ||
		intent.Version != 1 || intent.Targets == nil || len(intent.Targets) > targetLimit {
		return nil, invalidIntent
	}
	for _, target := range intent.Targets {
		if !filepath.IsAbs(target) || filepath.Base(target) == string(filepath.Separator) || !utf8.ValidString(target) {
			return nil, invalidIntent
		}
	}
	return sortedPathSet(intent.Targets), nil
}

// sortedPathSet is native's BTreeSet<PathBuf>: the paths in Rust's path
// order (core.ComparePaths, by components), each once. The skill registry
// (skill_installation/registry.rs read :27-54, remember :57-85) and
// uninstall's candidates and retained targets (uninstall.rs :23-74) are
// such sets.
func sortedPathSet(paths []string) []string {
	slices.SortStableFunc(paths, core.ComparePaths)
	return slices.CompactFunc(paths, func(a, b string) bool { return core.ComparePaths(a, b) == 0 })
}

func rememberGuideIntent(state *os.Root, existing, targets []string) error {
	return writeGuideIntent(state, existing, mergedGuideIntent(existing, targets))
}

func mergedGuideIntent(existing, targets []string) []string {
	return sortedPathSet(append(slices.Clone(existing), targets...))
}

func writeGuideIntent(state *os.Root, existing, retained []string) error {
	if slices.Equal(existing, retained) {
		return nil
	}
	body, err := json.Marshal(guideIntent{Version: 1, Targets: retained})
	if err != nil || len(body) > intentLimit || len(retained) > targetLimit {
		return invalidIntent
	}
	return replaceSkillRecord(state, intentName, body)
}

func replaceSkillRecord(state *os.Root, name string, body []byte) error {
	stage := ".tmt-install-" + rand.Text()
	file, err := state.OpenFile(stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer state.Remove(stage)
	_, writeErr := file.Write(body)
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	return state.Rename(stage, name)
}

type guidePublishMode uint8

const (
	replaceGuideLeaf guidePublishMode = iota
	replaceGuideDirectory
	linkAbsentGuide
)

func publishGuide(directory *os.Root, name, source string, mode guidePublishMode) (bool, error) {
	if mode == linkAbsentGuide {
		err := directory.Symlink(source, name)
		return err == nil, err
	}
	if current, err := directory.Readlink(name); err == nil && current == source {
		return false, nil
	}
	stage := ".tmt-install-" + rand.Text()
	if err := directory.Symlink(source, stage); err != nil {
		return false, err
	}
	defer directory.Remove(stage)
	info, err := directory.Lstat(name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if err == nil && info.IsDir() && mode == replaceGuideDirectory {
		if err := directory.RemoveAll(name); err != nil {
			return false, err
		}
	}
	err = directory.Rename(stage, name)
	return err == nil, err
}

// publishMissingSetupGuidance uses the same bundled generation, lock, intent
// and link writer as setup, but the approved target must still be absent.
var errChangedGuideScope = errors.New("A new provider skill target changed after approval; run setup again.")

// openPlannedGuideDirectory opens the skills directory of an approved new
// skill through whatever is above it, as native's publication does
// (skill_installation/files.rs resolved :46-66), and refuses a directory
// that is no longer the one the offer resolved. A directory the offer did
// not find has no pin and may be created.
func openPlannedGuideDirectory(guide SetupUpgradeSkill, create bool) (*os.Root, error) {
	directory := filepath.Dir(guide.Path)
	if create {
		if err := os.MkdirAll(directory, 0755); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	if guide.plannedDir != nil {
		if info, err := root.Stat("."); err != nil || !os.SameFile(info, guide.plannedDir) {
			root.Close()
			return nil, errChangedGuideScope
		}
	}
	return root, nil
}

func publishMissingSetupGuidance(root home.Root, guides []SetupUpgradeSkill) error {
	source, err := skills.BundledSourceRoot(root)
	if err != nil {
		return err
	}
	for _, guide := range guides {
		if !slices.Contains(skills.Names(), guide.Name) || !filepath.IsAbs(guide.Path) ||
			filepath.Base(guide.Path) != guide.Name || !utf8.ValidString(guide.Path) ||
			containsPath(guide.Path, source) || containsPath(source, guide.Path) {
			return errors.New("New skill scope is not an absent bundled target.")
		}
	}
	return withSkillInstallLock(root.Dir, func(state *os.Root, dir *os.File) error {
		intent, err := readGuideIntent(dir)
		if err != nil {
			return err
		}
		targets := make([]string, 0, len(guides))
		for _, guide := range guides {
			parent, err := openPlannedGuideDirectory(guide, false)
			if err == nil {
				_, err = parent.Lstat(guide.Name)
				parent.Close()
				if err == nil {
					return errChangedGuideScope
				}
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			targets = append(targets, guide.Path)
		}
		generation, err := skills.Install(root)
		if err != nil {
			return err
		}
		if err := rememberGuideIntent(state, intent, targets); err != nil {
			return err
		}
		for _, guide := range guides {
			parent, err := openPlannedGuideDirectory(guide, true)
			if err != nil {
				return err
			}
			_, err = publishGuide(parent, guide.Name, filepath.Join(generation, guide.Name), linkAbsentGuide)
			parent.Close()
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// skillCause prints the OS error behind a skill publication as native's
// io::Error does inside its sentences (skill_installation/files.rs link and
// atomic_write: "{error}"): std's text, without Go's operation and path. An
// error that is already a sentence keeps its text.
func skillCause(err error) error {
	switch err.(type) {
	case *fs.PathError, *os.LinkError, *os.SyscallError:
		return osCause{err}
	}
	return err
}

type osCause struct{ err error }

func (c osCause) Error() string { return sys.IOErrorText(c.err) }
func (c osCause) Unwrap() error { return c.err }
