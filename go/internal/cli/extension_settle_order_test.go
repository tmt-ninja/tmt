package cli

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// Native settle_publication reads the release's skills BEFORE it discovers
// the root (tmt-cli extension_install_command/skills.rs :151-152
// release_skills, then :166 ConfigPaths::discover): a release whose skills
// cannot be read answers EXTENSION_INSTALLATION_INVALID and the root is
// never discovered, so its managed move does not run. Go discovered first,
// so with both failing at once it gave the discovery's warning, and with
// only the release unreadable it had already moved the root.
func TestSkillRefreshReadsTheReleaseBeforeItDiscoversTheRootAsNative(t *testing.T) {
	discovered, settled := 0, 0
	discover := func() (home.Root, *output.Failure) {
		discovered++
		return home.Root{}, bindingFailure("NATIVE_ROOT_REFUSED", "Refusing to move Core data directory", 2)
	}
	settle := func(home.Root) *extensionSkillPublication {
		settled++
		return newExtensionSkillPublication(nil)
	}
	result := refreshSkillsInOrder([]string{"ops-skill"}, func() error { return errors.New("Managed release content differs from its receipt.") }, discover, settle)
	if result.warning == nil || result.warning.Code != "EXTENSION_INSTALLATION_INVALID" || discovered != 0 || settled != 0 {
		t.Fatalf("unreadable release: warning %+v, discovered %d, settled %d; want the release's failure and no discovery", result.warning, discovered, settled)
	}
	// A readable release goes on to the discovery, whose refusal is the
	// publication's warning.
	result = refreshSkillsInOrder([]string{"ops-skill"}, func() error { return nil }, discover, settle)
	if result.warning == nil || result.warning.Code != "NATIVE_ROOT_REFUSED" || discovered != 1 || settled != 0 {
		t.Fatalf("refused discovery: warning %+v, discovered %d, settled %d", result.warning, discovered, settled)
	}
}
