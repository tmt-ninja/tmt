package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"
)

// Native prints an io::Error inside "Could not publish skill at <target>:
// {error}" and "Could not write skill file <path>: {error}"
// (skill_installation/files.rs link and atomic_write): std's text for an OS
// error, without an operation or a path.
func TestSkillPublicationCauseIsStdText(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	refused := root.Symlink("/nowhere", "tmt")
	if refused == nil {
		t.Skip("this user may write a directory without write permission")
	}
	_, missing := os.Lstat(dir + "/gone/leaf")
	sentence := errors.New("Skill backup path is occupied.")
	staged := fmt.Errorf("Publication completed; could not remove owned staging entry %s: %w", "/stage", refused)
	for _, row := range []struct {
		name string
		err  error
		want string
	}{
		{"a refused link", refused, "Could not publish skill at /target: Permission denied (os error 13)"},
		{"a missing path", missing, "Could not publish skill at /target: No such file or directory (os error 2)"},
		{"a sentence", sentence, "Could not publish skill at /target: Skill backup path is occupied."},
		{"a sentence that names an OS cause", staged, "Could not publish skill at /target: " + staged.Error()},
	} {
		got := fmt.Errorf("Could not publish skill at %s: %w", "/target", skillCause(row.err))
		if got.Error() != row.want || !errors.Is(got, row.err) {
			t.Errorf("%s: %q, want %q", row.name, got, row.want)
		}
	}
	if !errors.Is(fmt.Errorf("x: %w", skillCause(refused)), fs.ErrPermission) {
		t.Error("the cause no longer unwraps to the OS error")
	}
}
