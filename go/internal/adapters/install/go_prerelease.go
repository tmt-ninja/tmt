package install

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// The isolated tmt-go install layout, as tmt-go-install.sh writes it:
// <prefix>/lib/tmt-go/<version>/{tmt-go,LICENSE,TMT-GO-INSTALL.md,
// THIRD-PARTY-NOTICES.txt} and the link <prefix>/bin/tmt-go ->
// ../lib/tmt-go/<version>/tmt-go. Nothing else under the prefix is touched:
// never bin/tmt or lib/tmt, and earlier version directories stay.

var goVersionDir = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-alpha\.(0|[1-9][0-9]*)$`)

var goInstallLinkTarget = regexp.MustCompile(`^\.\./lib/tmt-go/[^/]+/tmt-go$`)

// GoInstallation is the prefix the running tmt-go was installed under.
type GoInstallation struct {
	prefix string
}

func (i GoInstallation) Prefix() string { return i.prefix }

func (i GoInstallation) Link() string { return filepath.Join(i.prefix, "bin", "tmt-go") }

// ReadGoInstallation accepts only an executable at
// <prefix>/lib/tmt-go/<version>/tmt-go whose <prefix>/bin/tmt-go is an
// installer link. With TMT_GO_PREFIX set, it must name that same prefix.
func ReadGoInstallation(executable string, prefixOverride string) (GoInstallation, error) {
	unmanaged := errors.New("This tmt-go was not installed by tmt-go-install.sh, so tmt-go upgrade cannot update it. Run a release's tmt-go-install.sh instead. Nothing was changed.")
	if executable == "" {
		return GoInstallation{}, unmanaged
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil || filepath.Base(resolved) != "tmt-go" {
		return GoInstallation{}, unmanaged
	}
	versionDir := filepath.Dir(resolved)
	lib := filepath.Dir(versionDir)
	if !goVersionDir.MatchString(filepath.Base(versionDir)) || filepath.Base(lib) != "tmt-go" ||
		filepath.Base(filepath.Dir(lib)) != "lib" {
		return GoInstallation{}, unmanaged
	}
	installation := GoInstallation{prefix: filepath.Dir(filepath.Dir(lib))}
	if err := checkGoInstallLink(installation.Link()); err != nil {
		return GoInstallation{}, err
	}
	if prefixOverride != "" {
		named, err := filepath.EvalSymlinks(prefixOverride)
		if !filepath.IsAbs(prefixOverride) || err != nil || named != installation.prefix {
			return GoInstallation{}, fmt.Errorf("TMT_GO_PREFIX is %s, but this tmt-go is installed under %s. Run the tmt-go installed there, or unset TMT_GO_PREFIX. Nothing was changed.", prefixOverride, installation.prefix)
		}
	}
	return installation, nil
}

// checkGoInstallLink allows only an absent link or an earlier installer link.
func checkGoInstallLink(link string) error {
	info, err := os.Lstat(link)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		if target, err := os.Readlink(link); err == nil && goInstallLinkTarget.MatchString(target) {
			return nil
		}
	}
	return fmt.Errorf("%s exists and is not a tmt-go install link. Nothing was changed.", link)
}

// InstallGoVersion places files as <prefix>/lib/tmt-go/<version>/ (or keeps
// an identical existing one) and then switches <prefix>/bin/tmt-go to it
// atomically. It reports whether the version directory was new. On any
// failure the earlier link is left as it was.
func (i GoInstallation) InstallGoVersion(version string, files map[string][]byte) (bool, error) {
	if !goVersionDir.MatchString(version) {
		return false, fmt.Errorf("Invalid tmt-go version %q. Nothing was changed.", version)
	}
	link := i.Link()
	if err := checkGoInstallLink(link); err != nil {
		return false, err
	}
	bin := filepath.Join(i.prefix, "bin")
	lib := filepath.Join(i.prefix, "lib", "tmt-go")
	dest := filepath.Join(lib, version)
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return false, fmt.Errorf("Could not create %s: %v. Nothing was changed.", bin, err)
	}
	if err := os.MkdirAll(lib, 0o755); err != nil {
		return false, fmt.Errorf("Could not create %s: %v. Nothing was changed.", lib, err)
	}
	changed := false
	if info, err := os.Lstat(dest); err == nil {
		if !info.IsDir() || !sameGoExecutable(filepath.Join(dest, "tmt-go"), files["tmt-go"]) {
			return false, fmt.Errorf("%s exists with other contents. Nothing was changed.", dest)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := stageGoVersion(lib, dest, version, files); err != nil {
			return false, err
		}
		changed = true
	} else {
		return false, fmt.Errorf("Could not inspect %s: %v. Nothing was changed.", dest, err)
	}
	// Switch the link on the destination filesystem; rename replaces the link
	// itself, never what it points to.
	next := filepath.Join(bin, ".tmt-go."+strconv.Itoa(os.Getpid()))
	if err := os.Symlink(filepath.Join("..", "lib", "tmt-go", version, "tmt-go"), next); err != nil {
		return changed, fmt.Errorf("Could not prepare the tmt-go link: %v. The earlier link is unchanged.", err)
	}
	if err := os.Rename(next, link); err != nil {
		_ = os.Remove(next)
		return changed, fmt.Errorf("Could not switch %s: %v. The earlier link is unchanged.", link, err)
	}
	return changed, nil
}

func sameGoExecutable(path string, want []byte) bool {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
		return false
	}
	got, err := io.ReadAll(io.LimitReader(file, int64(len(want))+1))
	return err == nil && bytes.Equal(got, want)
}

// stageGoVersion writes a private temporary directory beside dest, new files
// only and never through a link, then renames it into place.
func stageGoVersion(lib, dest, version string, files map[string][]byte) (err error) {
	stage, err := os.MkdirTemp(lib, "."+version+".")
	if err != nil {
		return fmt.Errorf("Could not stage tmt-go %s: %v. Nothing was changed.", version, err)
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(stage)
		}
	}()
	for _, name := range []string{"tmt-go", "LICENSE", "TMT-GO-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
		data, ok := files[name]
		if !ok {
			return fmt.Errorf("The tmt-go archive has no %s. Nothing was changed.", name)
		}
		mode := os.FileMode(0o644)
		if name == "tmt-go" {
			mode = 0o755
		}
		if err := writeGoFile(stage, name, data, mode); err != nil {
			return fmt.Errorf("Could not stage tmt-go %s: %v. Nothing was changed.", version, err)
		}
	}
	if err := os.Chmod(stage, 0o755); err != nil {
		return fmt.Errorf("Could not stage tmt-go %s: %v. Nothing was changed.", version, err)
	}
	if err := os.Rename(stage, dest); err != nil {
		return fmt.Errorf("Could not place %s: %v. Nothing was changed.", dest, err)
	}
	return nil
}

func writeGoFile(stage, name string, data []byte, mode os.FileMode) error {
	dir, err := os.Open(stage)
	if err != nil {
		return err
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	err = errors.Join(err, file.Sync(), file.Chmod(mode), file.Close())
	return err
}
