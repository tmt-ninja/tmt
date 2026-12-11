// Package nativeguidance lets a paired row keep comparing Go with the pinned
// native release although the bundled guidance changed after that release
// (#6938, phase 2). The repository's skills tree, which the Go tmt embeds
// (skills.TestEmbeddedGuidesRetainMainRustAuthoredContent), is the source of
// truth for guidance; everything else stays compared with native. Replacer
// reads the release's own guide and reference bytes through its learn
// command and maps each, its sha256 and the skill-assets generation of its
// bundle to the tree's, so a docs edit never needs a native re-capture.
package nativeguidance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// NativeGeneration is the skill-assets generation of native's own bundle,
// the directory a native install links its guides from.
func NativeGeneration(t testing.TB, native string) string {
	t.Helper()
	learn := learner(t, native)
	var guides [][]byte
	for _, name := range skills.Names() {
		guides = append(guides, learn(name))
	}
	return skills.Generation(guides)
}

// learner runs native's learn --skill in a private world of its own.
func learner(t testing.TB, native string) func(args ...string) []byte {
	t.Helper()
	world := t.TempDir()
	env := append(tmuxtest.GuardEnv(), "PATH=/usr/bin:/bin", "HOME="+world,
		"TMT_HOME="+filepath.Join(world, "state"), "TMT_GO_HOME="+filepath.Join(world, "state-go"),
		"XDG_CONFIG_HOME="+filepath.Join(world, ".config"))
	return func(args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, native, append([]string{"learn", "--skill"}, args...)...)
		cmd.Env, cmd.Dir = env, world
		out, err := clitest.Output(cmd)
		if err != nil {
			t.Fatalf("native learn --skill %v: %v", args, err)
		}
		return out
	}
}

// Replacer maps native's bundled guidance in an output to the tree's.
func Replacer(t testing.TB, native string) *strings.Replacer {
	t.Helper()
	learn := learner(t, native)
	var pairs []string
	add := func(old, current []byte) {
		if bytes.Equal(old, current) {
			return
		}
		pairs = append(pairs, string(old), string(current),
			fmt.Sprintf("%x", sha256.Sum256(old)), fmt.Sprintf("%x", sha256.Sum256(current)))
	}
	var oldGuides, guides [][]byte
	for _, name := range skills.Names() {
		guide, err := skills.ReadGuide(name)
		if err != nil {
			t.Fatal(err)
		}
		old := learn(name)
		oldGuides, guides = append(oldGuides, old), append(guides, guide)
		add(old, guide)
		topics, err := skills.Topics(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, topic := range topics {
			reference, err := skills.ReadTopic(name, topic)
			if err != nil {
				t.Fatal(err)
			}
			add(learn(name, topic), reference)
		}
	}
	if old, current := skills.Generation(oldGuides), skills.Generation(guides); old != current {
		pairs = append(pairs, old, current)
	}
	// Longest first: a whole guide is replaced before any shorter text in it.
	type pair struct{ old, current string }
	var ordered []pair
	for i := 0; i < len(pairs); i += 2 {
		ordered = append(ordered, pair{pairs[i], pairs[i+1]})
	}
	slices.SortStableFunc(ordered, func(a, b pair) int { return len(b.old) - len(a.old) })
	pairs = pairs[:0]
	for _, p := range ordered {
		pairs = append(pairs, p.old, p.current)
	}
	return strings.NewReplacer(pairs...)
}
