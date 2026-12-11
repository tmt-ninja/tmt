package cli

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/skills"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native tmt-cli extension_install_command.rs, the Uninstall arm (:496-560)
// and its helpers failure() (:199-221) and prefix() (:155-162).
func TestExtensionRemoveFollowsNativeFailureAndQuestionShapes(t *testing.T) {
	// failure(): the inspection advice is appended; an interrupt exits 130.
	advice := " Inspect with: " + flavor.Binary + " extension ls"
	refusal := errors.New("Unmanaged tmt-ops command; refusing removal.")
	if got := extensionCommandFailure("EXTENSION_UNINSTALL_FAILED", refusal); got.Code != "EXTENSION_UNINSTALL_FAILED" ||
		got.Message != refusal.Error()+advice || got.ExitStatus() != 1 {
		t.Errorf("command removal failure = %+v", got)
	}
	interrupted := fmt.Errorf("removal stopped: %w", context.Canceled)
	if got := extensionCommandFailure("EXTENSION_SKILLS_FAILED", interrupted); got.Code != "EXTENSION_SKILLS_FAILED" ||
		got.Message != interrupted.Error()+advice || got.ExitStatus() != 130 {
		t.Errorf("interrupted failure = %+v", got)
	}

	// prefix(): one code for every command when the default cannot be found.
	lost := errors.New("Could not determine the default installation prefix.")
	if _, failure := extensionRemovePrefix(invocation{}, func() (string, error) { return "", lost }); failure == nil ||
		failure.Code != "EXTENSION_INSTALL_FAILED" || failure.Message != lost.Error() || failure.ExitStatus() != 1 {
		t.Errorf("default prefix failure = %+v", failure)
	}
	if prefix, failure := extensionRemovePrefix(invocation{}, func() (string, error) { return "/default", nil }); failure != nil || prefix != "/default" {
		t.Errorf("default prefix = %q, %+v", prefix, failure)
	}

	// The question lists each skill's targets in turn (owned_by keeps a map
	// by name whose values are sorted and unique; :513-521 joins them).
	owners := map[string]skills.OwnerRecord{
		"b-skill":  {Owner: "ops", Targets: []string{"/y/b-skill", "/x/b-skill", "/x/b-skill"}},
		"a-skill":  {Owner: "ops", Targets: []string{"/y/a-skill", "/x/a-skill"}},
		"c-remote": {Owner: "remote", Targets: []string{"/x/c-remote"}},
	}
	want := " and its agent skills a-skill, b-skill from /x/a-skill, /y/a-skill, /x/b-skill, /y/b-skill"
	if got := extensionOwnedSkillsWarning(owners, "ops"); got != want {
		t.Errorf("question = %q, want %q", got, want)
	}
	// The targets are paths, ordered by components as native's
	// Vec<PathBuf> (owned.rs :956-959): ".claude" before ".claude-work",
	// which the byte order has after; an equal path spelled twice is one.
	roots := map[string]skills.OwnerRecord{"a-skill": {Owner: "ops", Targets: []string{
		"/h/.claude-work/skills/a-skill", "/h/.claude/skills/a-skill", "/h/.claude//skills/a-skill",
	}}}
	if got, want := extensionOwnedSkillsWarning(roots, "ops"),
		" and its agent skills a-skill from /h/.claude/skills/a-skill, /h/.claude-work/skills/a-skill"; got != want {
		t.Errorf("question = %q, want %q", got, want)
	}
	if got := extensionOwnedSkillsWarning(owners, "colab"); got != "" {
		t.Errorf("an owner without skills adds %q", got)
	}
}
