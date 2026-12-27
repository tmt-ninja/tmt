//go:build darwin || linux

package install

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const maxOwnedSkills = 16
const maxOwnedFiles = 64
const maxOwnedFileBytes = 1 << 20
const skillAssetDir = "skill-assets"

type SkillFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type OwnedSkill struct {
	Name  string      `json:"name"`
	Files []SkillFile `json:"files"`
}

type OwnedPublication struct {
	Name    string  `json:"name"`
	Agent   *string `json:"agent"`
	Target  string  `json:"target"`
	Changed bool    `json:"changed"`
	Backup  *string `json:"backup"`
}

type OwnedRemoval struct {
	Removed []string `json:"removed"`
	Kept    []string `json:"kept"`
}

type SkillFault struct {
	Code    string
	Message string
}

func (f *SkillFault) Error() string { return f.Message }

func invalidOwnedSkill(message string, args ...any) error {
	return &SkillFault{"SKILL_INVALID", fmt.Sprintf(message, args...)}
}

func claimedOwnedSkill(name, owner string) error {
	return &SkillFault{"SKILL_OWNED_ELSEWHERE", fmt.Sprintf("Skill %s belongs to %s; nothing was published.", name, owner)}
}

func validateSkillOwner(owner string) error {
	if !skills.ValidOwner(owner) {
		return invalidOwnedSkill("Owner '%s' must be a lowercase extension name other than core.", owner)
	}
	return nil
}

func validateOwnedSkills(owner string, input []OwnedSkill) error {
	if err := validateSkillOwner(owner); err != nil {
		return err
	}
	if len(input) < 1 || len(input) > maxOwnedSkills {
		return invalidOwnedSkill("Supply 1 to %d skills.", maxOwnedSkills)
	}
	names := make(map[string]bool)
	for _, skill := range input {
		if !skills.ValidOwnedName(skill.Name) || names[skill.Name] {
			return invalidOwnedSkill("Skill name '%s' is invalid or repeated.", skill.Name)
		}
		names[skill.Name] = true
		if slices.Contains(skills.Names(), skill.Name) {
			return claimedOwnedSkill(skill.Name, "core")
		}
		if len(skill.Files) < 1 || len(skill.Files) > maxOwnedFiles {
			return invalidOwnedSkill("Skill %s needs 1 to %d files.", skill.Name, maxOwnedFiles)
		}
		paths := make(map[string]bool)
		for _, file := range skill.Files {
			if !validOwnedFile(file.Path) || paths[file.Path] || len(file.Content) > maxOwnedFileBytes {
				return invalidOwnedSkill("File '%s' in skill %s is not acceptable.", file.Path, skill.Name)
			}
			paths[file.Path] = true
		}
		if !paths["SKILL.md"] {
			return invalidOwnedSkill("Skill %s has no top-level SKILL.md.", skill.Name)
		}
		for path := range paths {
			for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
				if paths[parent] {
					return invalidOwnedSkill("Skill %s uses a file as a directory.", skill.Name)
				}
			}
		}
	}
	return nil
}

func validOwnedFile(path string) bool {
	return len(path) <= 512 &&
		!slices.ContainsFunc(strings.Split(path, "/"), func(part string) bool {
			return part == "" || len(part) > 255 || strings.HasPrefix(part, ".")
		})
}

// EnsureSkillPublicationRoots follows native ensure_publication_roots.
// Resolve aliases even when the store's final directories do not yet exist.
func EnsureSkillPublicationRoots(global, userHome string) error {
	global, err := filepath.Abs(global)
	if err != nil {
		return err
	}
	userHome, err = filepath.Abs(userHome)
	if err != nil {
		return err
	}
	if containsPath(userHome, global) {
		return nil
	}
	resolvedGlobal, err := resolveExistingAncestors(global)
	if err != nil {
		return err
	}
	resolvedHome, err := resolveExistingAncestors(userHome)
	if err != nil {
		return err
	}
	if containsPath(resolvedHome, resolvedGlobal) {
		return nil
	}
	return fmt.Errorf("the skill store %s is outside HOME %s, so links published under HOME would point into it. Make them agree: set HOME to a directory containing the store, or unset TMT_HOME and XDG_CONFIG_HOME",
		global, userHome)
}

type ownedSkillPolicy uint8

const (
	ownedSkillAPI ownedSkillPolicy = iota
	ownedSkillForced
	ownedSkillRelease
)

// InstallOwnedSkills publishes the native optional roots under the installation lock.
// It never reads or writes provider settings or opens identity storage.
func InstallOwnedSkills(root home.Root, owner string, input []OwnedSkill, force bool) ([]OwnedPublication, error) {
	policy := ownedSkillAPI
	if force {
		policy = ownedSkillForced
	}
	return installOwnedSkills(root, owner, input, policy)
}

func installOwnedSkills(root home.Root, owner string, input []OwnedSkill, policy ownedSkillPolicy) ([]OwnedPublication, error) {
	userHome, err := processHome()
	if err != nil {
		return nil, &SkillFault{"SKILL_INSTALL_FAILED", "Could not determine the home directory for agent skills."}
	}
	cwd, err := sys.PhysicalWorkingDirectory()
	if err != nil {
		return nil, &SkillFault{"SKILL_INSTALL_FAILED", "Could not determine the home directory for agent skills."}
	}
	if err := validateOwnedSkills(owner, input); err != nil {
		return nil, err
	}
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return nil, err
	}
	roots := detectedOwnedSkillRoots(userHome, cwd)
	published := make([]OwnedPublication, 0)
	err = withSkillInstallLock(global, func(state *os.Root, stateDir *os.File) error {
		registered, err := readGuideIntent(stateDir)
		if err != nil {
			return err
		}
		if err := addRegisteredOwnedSkillRoots(roots, registered, skillPathExists); err != nil {
			return err
		}
		owners, err := skills.ReadOwners(global)
		if err != nil {
			return err
		}
		assets, err := resolveExistingAncestors(filepath.Join(global, skillAssetDir))
		if err != nil {
			return err
		}
		if assets != filepath.Join(global, skillAssetDir) {
			return errors.New("managed skill store is not a directory: skill-assets")
		}
		plan, err := planOwnedSkills(roots, assets, owners, owner, input, policy)
		if err != nil {
			return err
		}
		for _, skill := range input {
			digest := ownedSkillDigest(skill.Name, skill.Files)
			if err := materializeOwnedSkill(state, owner, digest, skill); err != nil {
				return err
			}
			record := owners[skill.Name]
			record.Owner, record.Digest = owner, digest
			if record.Targets == nil {
				record.Targets = make([]string, 0)
			}
			for _, target := range plan {
				if target.Name == skill.Name && !slices.Contains(record.Targets, target.Target) {
					record.Targets = append(record.Targets, target.Target)
				}
			}
			owners[skill.Name] = record
		}
		if err := writeSkillOwners(state, global, owners); err != nil {
			return err
		}
		for _, item := range plan {
			itemSource := ownedSkillPath(assets, owner, owners[item.Name].Digest, item.Name)
			result, err := publishOwnedSkill(item, itemSource, assets, policy)
			if err != nil {
				return err
			}
			published = append(published, result)
		}
		return nil
	})
	return published, err
}

func detectedOwnedSkillRoots(userHome, cwd string) map[string]*string {
	providers, shared := providerGuidanceTargets(userHome, cwd, invoke.Getenv)
	// A PATH that is set and empty has no entry here, where native has one,
	// the working directory (providers.rs :39-41): a recorded divergence,
	// Go the stricter (PORTING, the environment item).
	path := filepath.SplitList(os.Getenv("PATH"))
	roots := make(map[string]*string)
	for _, provider := range providers {
		if provider.detected(cwd, path) {
			roots[provider.directory] = new(provider.agent)
		}
	}
	if len(roots) == 0 {
		roots[shared] = nil
	}
	return roots
}

func addRegisteredOwnedSkillRoots(roots map[string]*string, registered []string, exists func(string) (bool, error)) error {
	for _, target := range registered {
		if !slices.Contains(skills.Names(), filepath.Base(target)) {
			continue
		}
		if present, err := exists(target); err != nil {
			return err
		} else if present {
			parent := filepath.Dir(target)
			if _, exists := roots[parent]; !exists {
				roots[parent] = nil
			}
		}
	}
	return nil
}

// OwnedSkillsCurrent follows native owned.rs::owned_skills_current. It
// checks the existing owner ledger, exact source bytes and enrolled links.
func OwnedSkillsCurrent(root home.Root, owner string, input []OwnedSkill) (bool, error) {
	if len(input) == 0 {
		return true, nil
	}
	if err := validateOwnedSkills(owner, input); err != nil {
		return false, err
	}
	userHome, err := processHome()
	if err != nil {
		return false, err
	}
	cwd, err := sys.PhysicalWorkingDirectory()
	if err != nil {
		return false, err
	}
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return false, err
	}
	owners, err := skills.ReadOwners(global)
	if err != nil {
		return false, err
	}
	roots := detectedOwnedSkillRoots(userHome, cwd)
	registered, err := readGuideIntentAt(global)
	if err != nil {
		return false, err
	}
	if err := addRegisteredOwnedSkillRoots(roots, registered, unlinkedSkillPathExists); err != nil {
		return false, err
	}
	for _, skill := range input {
		digest := ownedSkillDigest(skill.Name, skill.Files)
		record := owners[skill.Name]
		if record.Owner != owner || record.Digest != digest {
			return false, nil
		}
		expected := ownedSkillPath(filepath.Join(global, skillAssetDir), owner, digest, skill.Name)
		matches, err := currentOwnedSkillSource(expected, skill.Name, digest)
		if err != nil || !matches {
			return false, err
		}
		for directory := range roots {
			if !slices.Contains(record.Targets, filepath.Join(directory, skill.Name)) ||
				!currentOwnedSkillLink(directory, skill.Name, expected) {
				return false, nil
			}
		}
	}
	return true, nil
}

func readGuideIntentAt(global string) ([]string, error) {
	root, err := openUnlinkedSetupRoot(global)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return readGuideIntent(dir)
}

func unlinkedSkillPathExists(target string) (bool, error) {
	root, err := openUnlinkedSetupRoot(filepath.Dir(target))
	if err == nil {
		defer root.Close()
		_, err = root.Lstat(filepath.Base(target))
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func currentOwnedSkillLink(directory, name, expected string) bool {
	root, err := openUnlinkedSetupRoot(directory)
	if err != nil {
		return false
	}
	defer root.Close()
	link, err := root.Readlink(name)
	return err == nil && link == expected
}

type ownedTarget struct {
	OwnedPublication
	actual    string
	prior     os.FileInfo
	unmanaged bool
	edited    string // TMT's own copy that somebody changed; the store keeps it
}

func planOwnedSkills(roots map[string]*string, assets string, owners map[string]skills.OwnerRecord, owner string, input []OwnedSkill, policy ownedSkillPolicy) ([]ownedTarget, error) {
	var plan []ownedTarget
	directories := slices.Sorted(maps.Keys(roots))
	for _, skill := range input {
		if record, exists := owners[skill.Name]; exists && record.Owner != owner && policy != ownedSkillForced {
			return nil, claimedOwnedSkill(skill.Name, record.Owner)
		}
		for _, root := range directories {
			target := filepath.Join(root, skill.Name)
			actual, err := checkedOwnedTarget(assets, target)
			if err != nil {
				return nil, err
			}
			prior, err := ownedTargetInfo(actual)
			if err != nil {
				return nil, err
			}
			item := ownedTarget{
				OwnedPublication: OwnedPublication{Name: skill.Name, Agent: roots[root], Target: target},
				actual:           actual, prior: prior,
			}
			if policy == ownedSkillRelease {
				// A release takes the name, but no text of a person goes away with it.
				if prior != nil {
					item.unmanaged = prior.IsDir()
					item.edited = editedOwnedSource(assets, actual, owner, owners)
				}
				plan = append(plan, item)
				continue
			}
			holder, exists, err := ownedTargetHolder(assets, actual, owners)
			if err != nil {
				return nil, err
			}
			current, err := ownedTargetInfo(actual)
			if err != nil {
				return nil, err
			}
			if !sameSkillEntry(prior, current) {
				return nil, fmt.Errorf("Skill target changed before publication: %s", target)
			}
			if policy != ownedSkillForced && exists && holder != owner {
				if holder != "" {
					return nil, claimedOwnedSkill(skill.Name, holder)
				}
				return nil, &SkillFault{"SKILL_CONFLICT", fmt.Sprintf("Refusing unmanaged skill path: %s.", target)}
			}
			item.unmanaged = exists && holder == ""
			plan = append(plan, item)
		}
	}
	return plan, nil
}

func checkedOwnedTarget(assets, target string) (string, error) {
	parent, err := resolveExistingAncestors(filepath.Dir(target))
	if err != nil {
		return "", err
	}
	location := filepath.Join(parent, filepath.Base(target))
	if containsPath(location, assets) || containsPath(assets, location) {
		return "", fmt.Errorf("Skill target overlaps bundled source: %s", target)
	}
	return location, nil
}

func skillPathExists(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func ownedTargetInfo(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return info, err
}

func sameSkillEntry(a, b os.FileInfo) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func publishOwnedSkill(item ownedTarget, source, assets string, policy ownedSkillPolicy) (OwnedPublication, error) {
	out := item.OwnedPublication
	actual, err := checkedOwnedTarget(assets, out.Target)
	if err != nil {
		return out, err
	}
	if actual != item.actual {
		return out, fmt.Errorf("Skill target changed before publication: %s", out.Target)
	}
	parent := filepath.Dir(actual)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return out, err
	}
	root, err := os.OpenRoot(filepath.Dir(parent))
	if err != nil {
		return out, err
	}
	defer root.Close()
	destination, err := root.OpenRoot(filepath.Base(parent))
	if err != nil {
		return out, err
	}
	defer destination.Close()
	if link, err := destination.Readlink(out.Name); err == nil && link == source {
		return out, nil
	}
	current, err := destination.Lstat(out.Name)
	if errors.Is(err, fs.ErrNotExist) {
		current, err = nil, nil
	}
	if err != nil {
		return out, err
	}
	if !sameSkillEntry(item.prior, current) {
		return out, fmt.Errorf("Skill target changed before publication: %s", out.Target)
	}
	if item.unmanaged {
		backup, err := backupOwnedSkill(root, filepath.Base(parent), out.Name, out.Target)
		if err != nil {
			return out, fmt.Errorf("Could not publish skill at %s: its folder could not be kept: %v", out.Target, skillCause(err))
		}
		out.Backup = &backup
	}
	if item.prior == nil || out.Backup != nil {
		err = destination.Symlink(source, out.Name)
		out.Changed = err == nil
	} else if policy == ownedSkillRelease {
		err = replaceReleaseSkillLink(destination, out.Target, source, current)
		out.Changed = err == nil
		if item.edited != "" {
			out.Backup = &item.edited
		}
	} else {
		out.Changed, err = publishGuide(destination, out.Name, source, replaceGuideLeaf)
	}
	if err != nil {
		message := fmt.Sprintf("Could not publish skill at %s: %v", out.Target, skillCause(err))
		if out.Backup != nil {
			message += "; recoverable backup: " + *out.Backup
		}
		return out, errors.New(message)
	}
	return out, nil
}

// replaceReleaseSkillLink follows the native release-only link publication.
func replaceReleaseSkillLink(destination *os.Root, target, source string, previous os.FileInfo) error {
	name := filepath.Base(target)
	if previous == nil {
		return destination.Symlink(source, name)
	}
	parent, err := destination.Open(".")
	if err != nil {
		return err
	}
	defer parent.Close()
	stage := ".tmt-install-" + installUUID()
	if err := destination.Symlink(source, stage); err != nil {
		return err
	}
	pending := func() error {
		entry, err := destination.Lstat(name)
		if err != nil {
			return err
		}
		if !sameSkillEntry(previous, entry) {
			return fmt.Errorf("Skill target changed before publication: %s", target)
		}
		return destination.Rename(stage, name)
	}()
	if err := sys.UnlinkEntry(parent, stage, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
		status := "Publication completed"
		if pending != nil {
			status = pending.Error()
		}
		return fmt.Errorf("%s; could not remove owned staging entry %s: %w",
			status, filepath.Join(filepath.Dir(target), stage), err)
	}
	return pending
}

func backupOwnedSkill(root *os.Root, parent, name, target string) (string, error) {
	const directory = ".tmt-skill-backups"
	if err := root.Mkdir(directory, 0755); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	if info, err := root.Lstat(directory); err != nil || !info.IsDir() {
		return "", errors.New("Skill backup location is not a directory.")
	}
	leaf := fmt.Sprintf("%s.backup-%d-%s", name, time.Now().UnixMilli(), installUUID())
	path := filepath.Join(directory, leaf)
	if _, err := root.Lstat(path); err == nil {
		return "", errors.New("Skill backup path is occupied.")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if err := root.Rename(filepath.Join(parent, name), path); err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(filepath.Dir(target)), path), nil
}

func writeSkillOwners(state *os.Root, global string, owners map[string]skills.OwnerRecord) error {
	body, err := skills.EncodeOwners(owners)
	if err != nil {
		return err
	}
	if err := replaceSkillRecord(state, skills.OwnersFile, body); err != nil {
		return fmt.Errorf("Could not write skill file %s: %w", filepath.Join(global, skills.OwnersFile), skillCause(err))
	}
	return nil
}

func RemoveOwnedSkills(root home.Root, owner string, selection *[]string) (OwnedRemoval, error) {
	out := OwnedRemoval{Removed: []string{}, Kept: []string{}}
	if err := validateSkillOwner(owner); err != nil {
		return out, err
	}
	if selection != nil {
		names := make(map[string]bool)
		if len(*selection) == 0 || len(*selection) > maxOwnedSkills || slices.ContainsFunc(*selection, func(name string) bool {
			duplicate := names[name]
			names[name] = true
			return duplicate || !skills.ValidOwnedName(name)
		}) {
			return out, invalidOwnedSkill("Select 1 to %d distinct skill names.", maxOwnedSkills)
		}
	}
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return out, err
	}
	err = withSkillInstallLock(global, func(state *os.Root, stateDir *os.File) error {
		owners, err := skills.ReadOwners(global)
		if err != nil {
			return err
		}
		assets, err := resolveExistingAncestors(filepath.Join(global, skillAssetDir))
		if err != nil {
			return err
		}
		if assets != filepath.Join(global, skillAssetDir) {
			return errors.New("managed skill store is not a directory: skill-assets")
		}
		retired := make(map[string]bool)
		for _, name := range slices.Sorted(maps.Keys(owners)) {
			record := owners[name]
			if record.Owner != owner || selection != nil && !slices.Contains(*selection, name) {
				continue
			}
			seen := make(map[string]bool)
			for _, target := range record.Targets {
				retired[target] = true
				actual, err := checkedOwnedTarget(assets, target)
				if err != nil {
					return err
				}
				if seen[actual] {
					continue
				}
				seen[actual] = true
				holder, exists, err := ownedTargetHolder(assets, actual, owners)
				if err != nil {
					return err
				}
				switch {
				case holder == owner:
					if err := removeOwnedLink(actual, assets, owner, owners); err != nil {
						return err
					}
					out.Removed = append(out.Removed, target)
				case exists:
					out.Kept = append(out.Kept, target)
				}
			}
			delete(owners, name)
		}
		existing, err := readGuideIntent(stateDir)
		if err != nil {
			return err
		}
		retained := slices.DeleteFunc(slices.Clone(existing), func(path string) bool { return retired[path] })
		if err := writeGuideIntent(state, existing, retained); err != nil {
			return err
		}
		return writeSkillOwners(state, global, owners)
	})
	return out, err
}

func removeOwnedLink(target, assets, owner string, owners map[string]skills.OwnerRecord) error {
	directory, err := os.OpenRoot(filepath.Dir(target))
	if err != nil {
		return err
	}
	defer directory.Close()
	leaf := filepath.Base(target)
	// Pin the target directory and refuse a substituted non-link entry.
	link, err := directory.Readlink(leaf)
	if err != nil {
		return err
	}
	holder, _, err := ownedTargetHolder(assets, target, owners)
	if err != nil {
		return err
	}
	fresh, err := directory.Readlink(leaf)
	if err != nil {
		return err
	}
	if holder != owner || fresh != link {
		return fmt.Errorf("Skill target changed before removal: %s", target)
	}
	return directory.Remove(leaf)
}

// movePageSkills follows only previously recorded, still managed links. Publish
// each replacement before dropping its old name so a retry can finish either step.
func movePageSkills(root home.Root, bundle []OwnedSkill) error {
	global, err := resolveExistingAncestors(root.Dir)
	if err != nil {
		return err
	}
	return withSkillInstallLock(global, func(state *os.Root, _ *os.File) error {
		owners, err := skills.ReadOwners(global)
		if err != nil {
			return err
		}
		assets, err := resolveExistingAncestors(filepath.Join(global, skillAssetDir))
		if err != nil {
			return err
		}
		if assets != filepath.Join(global, skillAssetDir) {
			return errors.New("managed skill store is not a directory: skill-assets")
		}
		for _, name := range []string{"tmt-colab", "tmt-design-system"} {
			old := owners[name]
			if old.Owner != "colab" {
				continue
			}
			next := name
			if name == "tmt-colab" {
				next = "tmt-page"
			}
			index := slices.IndexFunc(bundle, func(skill OwnedSkill) bool { return skill.Name == next })
			if index < 0 {
				return fmt.Errorf("The page release lacks %s.", next)
			}
			skill := bundle[index]
			if err := validateOwnedSkills("page", []OwnedSkill{skill}); err != nil {
				return err
			}
			record := owners[next]
			if name != next && record.Owner != "" && record.Owner != "page" {
				return claimedOwnedSkill(next, record.Owner)
			}
			record.Owner, record.Digest = "page", ownedSkillDigest(next, skill.Files)
			if record.Targets == nil {
				record.Targets = []string{}
			}
			if err := materializeOwnedSkill(state, "page", record.Digest, skill); err != nil {
				return err
			}
			source := ownedSkillPath(assets, "page", record.Digest, next)
			var retire []string
			for _, target := range old.Targets {
				if filepath.Base(target) != name {
					return errors.New("Invalid recorded skill target.")
				}
				actual, err := checkedOwnedTarget(assets, target)
				if err != nil {
					return err
				}
				holder, _, err := ownedTargetHolder(assets, actual, owners)
				if err != nil {
					return err
				}
				if holder != "colab" {
					continue
				}
				dest := filepath.Join(filepath.Dir(actual), next)
				prior, err := ownedTargetInfo(dest)
				if err != nil {
					return err
				}
				owner, exists, err := ownedTargetHolder(assets, dest, owners)
				if err != nil {
					return err
				}
				if exists && owner != "page" && !(next == name && owner == "colab") {
					return fmt.Errorf("Leave the existing skill at %s untouched. Resolve the conflict and run tmt upgrade again.", dest)
				}
				link := filepath.Join(filepath.Dir(target), next)
				item := ownedTarget{OwnedPublication: OwnedPublication{Name: next, Target: link}, actual: dest, prior: prior}
				if _, err := publishOwnedSkill(item, source, assets, ownedSkillRelease); err != nil {
					return err
				}
				if !slices.Contains(record.Targets, link) {
					record.Targets = append(record.Targets, link)
				}
				if name != next && !slices.Contains(retire, actual) {
					retire = append(retire, actual)
				}
			}
			owners[next] = record
			if err := writeSkillOwners(state, global, owners); err != nil {
				return err
			}
			if name != next {
				for _, target := range retire {
					if err := removeOwnedLink(target, assets, "colab", owners); err != nil {
						return err
					}
				}
				delete(owners, name)
				if err := writeSkillOwners(state, global, owners); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
