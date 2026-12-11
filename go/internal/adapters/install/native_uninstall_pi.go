package install

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// piExtensionUninstallTarget is native pi::user_extension::target_dir.
func piExtensionUninstallTarget(userHome string) (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return filepath.Join(piAgentDirectory(userHome, cwd, invoke.Getenv("PI_CODING_AGENT_DIR")), "extensions", "tmt"), nil
}

// markedProviderMod is native provider_mod::is_managed: a real directory
// whose marker names TMT as its owner.
func markedProviderMod(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.IsDir() {
		return false, err
	}
	directory, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer directory.Close()
	_, ok := readProviderMarker(directory)
	return ok, nil
}

// planPiExtensionUninstall is native user_extension::plan_uninstall: the
// managed extension is removed, anything else at its path is kept.
func planPiExtensionUninstall(userHome string) (target string, managed, foreign bool, err error) {
	target, err = piExtensionUninstallTarget(userHome)
	if err != nil {
		return "", false, false, err
	}
	if managed, err = markedProviderMod(target); err != nil || managed {
		return target, managed, false, err
	}
	present, err := skillPathPresent(target)
	return target, false, present, err
}

// uninstallPiExtension is native user_extension::uninstall: it sets the
// managed directory aside, rechecks its marker there, and only then
// deletes it.
func uninstallPiExtension(userHome string) (string, error) {
	target, managed, _, err := planPiExtensionUninstall(userHome)
	if err != nil || !managed {
		return "", err
	}
	old := filepath.Join(filepath.Dir(target), ".tmt-mod-old-"+rand.Text())
	if err := os.Rename(target, old); err != nil {
		return "", err
	}
	if marked, err := markedProviderMod(old); err != nil || !marked {
		return "", errors.Join(errors.New(target+" changed while it was being replaced; it was left as it is."), err,
			os.Rename(old, target))
	}
	return target, os.RemoveAll(old)
}

// removeHerdrKeys is native herdr_keys::remove: it drops the one managed
// block (and the newline before it), keeping every other byte. It answers
// false when there is no intact block, which is left for the user.
func removeHerdrKeys(path string) (bool, error) {
	original, err := readHerdrConfig(path)
	if err != nil {
		return false, err
	}
	text := string(original)
	start, end, valid := herdrManagedMarkers(text)
	if !valid || start < 0 {
		return false, nil
	}
	if strings.HasSuffix(text[:start], "\n") {
		start--
	}
	next := text[:start] + text[end:]
	if _, err := publishHerdrKeys(path, original, []byte(next), func(string) string { return "" }); err != nil {
		return false, err
	}
	return true, nil
}
