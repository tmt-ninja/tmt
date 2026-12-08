package install

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
)

// Native keeps the skill registry and uninstall's candidates and retained
// targets as BTreeSet<PathBuf> (skill_installation/registry.rs :27-54,
// :57-85; uninstall.rs :23-74): Rust's path order, by components, so a root
// named ".claude" comes before its sibling ".claude-work", which the byte
// order has after. That order is the standard library's documented one, not
// a run of native.
func TestSkillPathSetsKeepNativePathOrder(t *testing.T) {
	const first, second = "/h/.claude/skills", "/h/.claude-work/skills"
	if got := mergedGuideIntent([]string{second + "/tmt"}, []string{first + "/tmt", first + "//tmt"}); !slices.Equal(got, []string{first + "/tmt", second + "/tmt"}) {
		t.Errorf("merged registry = %q", got)
	}

	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, intentName),
		[]byte(`{"version":1,"targets":["`+second+`/tmt","`+first+`/tmt"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	directory, err := os.Open(state)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	if got, err := readGuideIntent(directory); err != nil || !slices.Equal(got, []string{first + "/tmt", second + "/tmt"}) {
		t.Errorf("registry read = %q (%v)", got, err)
	}

	names := skills.Names()
	candidates := skillUninstallCandidates([]string{second, first}, nil)
	if len(candidates) != 2*len(names) || filepath.Dir(candidates[0]) != first || filepath.Dir(candidates[len(candidates)-1]) != second {
		t.Errorf("candidates = %q", candidates)
	}

	owners := map[string]skills.OwnerRecord{
		"tmt-office": {Owner: "office", Targets: []string{second + "/tmt-office", first + "/tmt-office"}},
	}
	retained, err := retainedSkillTargets(nil, state, nil, owners)
	if err != nil || !slices.Equal(retained, []string{first + "/tmt-office", second + "/tmt-office"}) {
		t.Errorf("retained = %q (%v)", retained, err)
	}
}
