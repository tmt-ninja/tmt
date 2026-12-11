package install

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestInstallGuidanceRefusesResolvedSourceOverlapBeforeLock(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "go")}
	assetRoot := filepath.Join(root.Dir, "skill-assets")
	if err := os.MkdirAll(assetRoot, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(world, "alias")
	if err := os.Symlink(assetRoot, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallGuidance(root, alias); err == nil || !strings.Contains(err.Error(), "Skill target overlaps bundled source") {
		t.Fatalf("overlap = %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "skill-install.lock")); !os.IsNotExist(err) {
		t.Fatalf("overlap created lock: %v", err)
	}
}

func TestInstallGuidanceReplacesOnlyCatalogLeaves(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	world := t.TempDir()
	root := home.Root{Dir: filepath.Join(world, "go")}
	target := filepath.Join(world, "skills")
	foreign := filepath.Join(world, "unrelated")
	for _, directory := range []string{target, foreign} {
		if err := os.Mkdir(directory, 0700); err != nil {
			t.Fatal(err)
		}
	}
	foreignFile := filepath.Join(foreign, "SKILL.md")
	if err := os.WriteFile(foreignFile, []byte("private fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, filepath.Join(target, "tmt")); err != nil {
		t.Fatal(err)
	}
	report, err := InstallGuidance(root, target)
	if err != nil || len(report.Installed) != 2 || !report.Installed[0].Changed {
		t.Fatalf("publication = %+v, %v", report, err)
	}
	if actual, err := os.ReadFile(foreignFile); err != nil || string(actual) != "private fixture" {
		t.Fatalf("changed the old symlink destination: %s, %v", actual, err)
	}
	source, err := os.Readlink(filepath.Join(target, "tmt"))
	if err != nil || source == foreign || filepath.Base(source) != skills.Names()[0] {
		t.Fatalf("published link = %s, %v", source, err)
	}
}

func TestInstallGuidanceFileLeafFollowsTheFlavor(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	for _, link := range []bool{false, true} {
		world := t.TempDir()
		root := home.Root{Dir: filepath.Join(world, "go")}
		target := filepath.Join(world, "prefix", "bin")
		if err := os.MkdirAll(target, 0700); err != nil {
			t.Fatal(err)
		}
		leaf := filepath.Join(target, "tmt")
		binary := leaf
		if link {
			binary = filepath.Join(world, "native-executable")
		}
		if err := os.WriteFile(binary, []byte("native fixture"), 0700); err != nil {
			t.Fatal(err)
		}
		if link {
			if err := os.Symlink(binary, leaf); err != nil {
				t.Fatal(err)
			}
		}
		_, err := InstallGuidance(root, target)
		if replacesOccupiedSkillTargets() {
			// The merged build publishes over the leaf like native replace_link;
			// a link's destination is never written through.
			source, linkErr := os.Readlink(leaf)
			if err != nil || linkErr != nil || filepath.Base(source) != skills.Names()[0] {
				t.Fatalf("binary link=%v: %v, leaf -> %s (%v)", link, err, source, linkErr)
			}
			if body, err := os.ReadFile(binary); link && (err != nil || string(body) != "native fixture") {
				t.Fatalf("the link's destination changed: %s %v", body, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), "Skill target is a file") {
			t.Fatalf("binary link=%v: %v", link, err)
		}
		if body, err := os.ReadFile(leaf); err != nil || string(body) != "native fixture" {
			t.Fatalf("native binary changed: %s %v", body, err)
		}
		if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
			t.Fatalf("refused target created state: %v", err)
		}
	}
}

func TestInstallRetirementPreservesChangedFormerAndForeignSuccessor(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	for _, scenario := range []string{"changed former bytes", "unmanaged former directory", "foreign successor"} {
		t.Run(scenario, func(t *testing.T) {
			world := t.TempDir()
			root := home.Root{Dir: filepath.Join(world, "state")}
			target := filepath.Join(world, "fake-claude-home", "skills")
			body := []byte("prior managed guidance\n")
			source := filepath.Join(root.Dir, "skill-assets", fmt.Sprintf("%x", sha256.Sum256(body)), "tmux-team")
			if err := os.MkdirAll(source, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(target, 0700); err != nil {
				t.Fatal(err)
			}
			former := filepath.Join(target, "tmux-team")
			main := filepath.Join(target, "tmt")
			if scenario == "unmanaged former directory" {
				if err := os.Mkdir(former, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(former, "SKILL.md"), body, 0600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(source, former); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "changed former bytes":
				body = []byte("user edits\n")
			case "foreign successor":
				if err := os.Mkdir(main, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(main, "SKILL.md"), []byte("keep this\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(source, "SKILL.md"), body, 0600); err != nil {
				t.Fatal(err)
			}
			report, err := InstallGuidance(root, target)
			if err == nil || !strings.Contains(err.Error(), "former skill targets were preserved") || len(report.Installed) != 0 {
				t.Fatalf("expected retirement refusal, report %+v, error %v", report, err)
			}
			if scenario == "unmanaged former directory" {
				if data, err := os.ReadFile(filepath.Join(former, "SKILL.md")); err != nil || string(data) != string(body) {
					t.Fatalf("unmanaged former guidance changed: %q (%v)", data, err)
				}
			} else if link, err := os.Readlink(former); err != nil || link != source {
				t.Fatalf("former link changed: %s (%v)", link, err)
			}
			if scenario == "foreign successor" {
				if data, err := os.ReadFile(filepath.Join(main, "SKILL.md")); err != nil || string(data) != "keep this\n" {
					t.Fatalf("foreign guidance was replaced: %q (%v)", data, err)
				}
			} else if _, err := os.Lstat(main); !os.IsNotExist(err) {
				t.Fatalf("changed former source created a successor: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(target, "tmt-inbox")); !os.IsNotExist(err) {
				t.Fatalf("refused retirement added sibling guidance: %v", err)
			}
		})
	}
}

func TestRefreshGuidanceOnlyPublishesExistingRecordedTargets(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := home.Root{Dir: filepath.Join(base, "state")}
	if report, err := RefreshGuidance(root, "", false); err != nil || len(report.Refreshed) != 0 {
		t.Fatalf("fresh refresh = %+v, %v", report, err)
	}
	if _, err := os.Lstat(root.Dir); !os.IsNotExist(err) {
		t.Fatalf("fresh refresh provisioned state: %v", err)
	}
	targetDir := filepath.Join(base, "skills")
	if _, err := InstallGuidance(root, targetDir); err != nil {
		t.Fatal(err)
	}
	current, missing := filepath.Join(targetDir, "tmt"), filepath.Join(targetDir, "tmt-inbox")
	source, err := os.Readlink(current)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{current, missing} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	old := []byte("prior managed guide\n")
	prior := filepath.Join(root.Dir, "skill-assets", fmt.Sprintf("%x", sha256.Sum256(old)), "tmt")
	if err := os.MkdirAll(prior, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prior, "SKILL.md"), old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(prior, current); err != nil {
		t.Fatal(err)
	}
	unrecorded := filepath.Join(targetDir, "unrecorded")
	if err := os.Symlink(prior, unrecorded); err != nil {
		t.Fatal(err)
	}
	report, err := RefreshGuidance(root, "", false)
	if err != nil || len(report.Refreshed) != 1 || report.Refreshed[0] != (RefreshedGuidance{Target: current, Changed: true}) ||
		len(report.Skipped) != 1 || report.Skipped[0] != missing || len(report.Conflicts) != 0 {
		t.Fatalf("refresh = %+v, %v", report, err)
	}
	if next, err := os.Readlink(current); err != nil || next != source {
		t.Fatalf("refreshed link = %q, %v", next, err)
	}
	if next, err := os.Readlink(unrecorded); err != nil || next != prior {
		t.Fatalf("unrecorded link changed = %q, %v", next, err)
	}
	if _, err := os.Lstat(missing); !os.IsNotExist(err) {
		t.Fatalf("refresh republished a missing skill: %v", err)
	}
	replay, err := RefreshGuidance(root, "", false)
	if err != nil || len(replay.Refreshed) != 1 || replay.Refreshed[0] != (RefreshedGuidance{Target: current}) {
		t.Fatalf("refresh replay = %+v, %v", replay, err)
	}
}

// The seam is pinned per flavor: the standalone flavor and the trial keep an
// occupied skill target, and only the merged build replaces it.
func TestOccupiedSkillTargetSeamByFlavor(t *testing.T) {
	want := map[[2]bool]bool{{false, false}: false, {true, false}: true, {true, true}: false}
	if got, known := replacesOccupiedSkillTargets(), want[[2]bool{flavor.NativeCompatible, flavor.Trial}]; got != known {
		t.Fatalf("nativecompat=%t trial=%t replaces occupied skill targets = %t", flavor.NativeCompatible, flavor.Trial, got)
	}
}

func TestRefreshGuidanceOccupiedAndLinkedPathsFollowTheFlavor(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	for _, scenario := range []string{"unmarked directory", "foreign link", "linked parent", "edited generation", "broken link"} {
		t.Run(scenario, func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root := home.Root{Dir: filepath.Join(base, "state")}
			parent := filepath.Join(base, "skills")
			if _, err := InstallGuidance(root, parent); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(parent, "tmt")
			before, err := os.Readlink(target)
			if err != nil {
				t.Fatal(err)
			}
			check := target
			foreign := filepath.Join(base, "outside")
			switch scenario {
			case "linked parent":
				if err := os.Rename(parent, foreign); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(foreign, parent); err != nil {
					t.Fatal(err)
				}
				check = filepath.Join(foreign, "tmt")
			case "edited generation":
				if err := os.WriteFile(filepath.Join(before, "SKILL.md"), []byte("edited"), 0600); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.Remove(target); err != nil {
					t.Fatal(err)
				}
				if scenario == "unmarked directory" {
					if err := os.Mkdir(target, 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(target, "SKILL.md"), []byte("user skill"), 0600); err != nil {
						t.Fatal(err)
					}
				} else {
					if scenario == "broken link" {
						foreign = filepath.Join(root.Dir, "skill-assets", strings.Repeat("a", 64), "tmt")
					}
					if err := os.Symlink(foreign, target); err != nil {
						t.Fatal(err)
					}
					before = foreign
				}
			}
			report, err := RefreshGuidance(root, "", false)
			if replacesOccupiedSkillTargets() {
				// The merged build republishes the bundled name over whatever is
				// there, like native refresh.rs; nothing is written through a link.
				got, linkErr := os.Readlink(check)
				if scenario == "edited generation" {
					// Both runtimes refuse to materialize over an edited current
					// generation (native assets.rs), so nothing is published.
					if err == nil || !strings.Contains(err.Error(), "has been modified or is invalid") ||
						len(report.Conflicts) != 0 || linkErr != nil || got != before {
						t.Fatalf("edited generation = %+v, %v; link %q (%v)", report, err, got, linkErr)
					}
					return
				}
				if err != nil || len(report.Conflicts) != 0 || linkErr != nil || filepath.Base(got) != "tmt" ||
					filepath.Base(filepath.Dir(filepath.Dir(got))) != "skill-assets" ||
					!slices.ContainsFunc(report.Refreshed, func(item RefreshedGuidance) bool { return item.Target == target }) {
					t.Fatalf("merged refresh = %+v, %v; link %q (%v)", report, err, got, linkErr)
				}
				return
			}
			if err == nil || !slices.Contains(report.Conflicts, target) {
				t.Fatalf("unsafe refresh = %+v, %v", report, err)
			}
			if scenario == "unmarked directory" {
				if body, err := os.ReadFile(filepath.Join(check, "SKILL.md")); err != nil || string(body) != "user skill" {
					t.Fatalf("unmarked skill = %q, %v", body, err)
				}
			} else if got, err := os.Readlink(check); err != nil || got != before {
				t.Fatalf("refused link = %q, %v", got, err)
			}
		})
	}
}

func TestFormerGuidanceObservationPreservesPrivateNamespace(t *testing.T) {
	for _, scenario := range []string{"missing", "verified", "edited", "occupied successor", "managed successor", "relocated"} {
		t.Run(scenario, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root := home.Root{Dir: filepath.Join(world, ".config", "tmt")}
			dir := filepath.Join(world, "skills")
			former, main := filepath.Join(dir, skills.FormerMain), filepath.Join(dir, "tmt")
			assetRoot := filepath.Join(root.Dir, "skill-assets")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.MkdirAll(dir, 0700))
			must(os.MkdirAll(root.Dir, 0700))
			must(os.WriteFile(filepath.Join(root.Dir, intentName), fmt.Appendf(nil, `{"version":1,"targets":[%q]}`, former), 0600))
			old := []byte("verified former guidance")
			source := filepath.Join(assetRoot, fmt.Sprintf("%x", sha256.Sum256(old)), skills.FormerMain)
			want := formerGuidanceObservation{}
			wantConflict := ""
			if scenario != "missing" {
				must(os.MkdirAll(source, 0700))
				if scenario == "edited" {
					old = []byte("local edits")
					wantConflict = former
				}
				must(os.WriteFile(filepath.Join(source, "SKILL.md"), old, 0600))
				if scenario == "relocated" {
					source = filepath.Join(world, ".config", "tmux-team", "skill-assets", filepath.Base(filepath.Dir(source)), skills.FormerMain)
				}
				must(os.Symlink(source, former))
				want.link = source
			}
			if scenario == "occupied successor" {
				must(os.Mkdir(main, 0700))
				must(os.WriteFile(filepath.Join(main, "SKILL.md"), []byte("user owned"), 0600))
				wantConflict = main
			}
			if scenario == "managed successor" {
				generation, err := skills.Install(root)
				must(err)
				want.prior = filepath.Join(generation, "tmt")
				must(os.Symlink(want.prior, main))
			}
			if wantConflict != "" {
				want = formerGuidanceObservation{}
			}
			before := snapshotNativeInspection(t, world)
			pinned, err := os.OpenRoot(dir)
			must(err)
			defer pinned.Close()
			got, conflict, err := observeFormerGuidance(pinned, root, dir, assetRoot, "tmt")
			if err != nil || conflict != wantConflict || got.link != want.link || got.prior != want.prior {
				t.Fatalf("observation=%+v conflict=%q error=%v, want %+v %q", got, conflict, err, want, wantConflict)
			}
			if after := snapshotNativeInspection(t, world); !reflect.DeepEqual(before, after) {
				t.Fatal("observation changed the private namespace")
			}
		})
	}
}

func TestFormerGuidanceSettlementPreservesUnconfirmedRetirement(t *testing.T) {
	for _, scenario := range []string{"publication failure", "changed old source"} {
		t.Run(scenario, func(t *testing.T) {
			world, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root := home.Root{Dir: filepath.Join(world, "state")}
			dir := filepath.Join(world, "skills")
			former, main := filepath.Join(dir, skills.FormerMain), filepath.Join(dir, "tmt")
			assetRoot := filepath.Join(root.Dir, "skill-assets")
			old := []byte("old managed guide")
			source := filepath.Join(assetRoot, fmt.Sprintf("%x", sha256.Sum256(old)), skills.FormerMain)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.MkdirAll(source, 0700))
			must(os.MkdirAll(dir, 0700))
			must(os.WriteFile(filepath.Join(source, "SKILL.md"), old, 0600))
			must(os.Symlink(source, former))
			must(os.WriteFile(filepath.Join(root.Dir, intentName), fmt.Appendf(nil, `{"version":1,"targets":[%q]}`, former), 0600))
			generation, err := skills.Install(root)
			must(err)
			directory, err := os.OpenRoot(dir)
			must(err)
			defer directory.Close()
			err = withSkillInstallLock(root.Dir, func(state *os.Root, registry *os.File) error {
				intent, err := readGuideIntent(registry)
				must(err)
				observed, conflict, err := observeFormerGuidance(directory, root, dir, assetRoot, "tmt")
				must(err)
				if conflict != "" || observed.link != source {
					t.Fatalf("observed former = %+v, conflict = %q", observed, conflict)
				}
				failed := errors.New("private publication refusal")
				result, err := settleFormerGuidance(state, directory, root, main, intent, observed, func() (bool, error) {
					seen, err := readGuideIntent(registry)
					must(err)
					if !slices.Equal(seen, []string{main, former}) {
						t.Fatalf("successor intent was not persisted before publication: %v", seen)
					}
					if scenario == "publication failure" {
						return false, failed
					}
					must(directory.Symlink(filepath.Join(generation, "tmt"), "tmt"))
					must(os.WriteFile(filepath.Join(source, "SKILL.md"), []byte("local edit"), 0600))
					return true, nil
				})
				if scenario == "publication failure" {
					if !errors.Is(err, failed) || result.conflict != "" {
						t.Fatalf("publication refusal = %+v, %v", result, err)
					}
					if _, err := directory.Lstat("tmt"); !os.IsNotExist(err) {
						t.Fatalf("failed publication added successor: %v", err)
					}
				} else {
					if err != nil || result.conflict != former {
						t.Fatalf("changed source = %+v, %v", result, err)
					}
					if body, err := os.ReadFile(filepath.Join(source, "SKILL.md")); err != nil || string(body) != "local edit" {
						t.Fatalf("edit was not preserved: %q (%v)", body, err)
					}
				}
				seen, err := readGuideIntent(registry)
				must(err)
				if link, err := directory.Readlink(skills.FormerMain); err != nil || link != source || !slices.Equal(seen, []string{main, former}) {
					t.Fatalf("former link=%q error=%v intent=%v", link, err, seen)
				}
				return nil
			})
			must(err)
		})
	}
}
