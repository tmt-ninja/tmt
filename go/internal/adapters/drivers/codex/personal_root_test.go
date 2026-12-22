package codex

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// With another CODEX_HOME, Codex does not read ~/.codex from a repository
// below the home directory, so its hooks and plugins do not stop TMT's hooks.
func TestAnotherCodexHomeIgnoresThePersonalRootAboveTheProject(t *testing.T) {
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	repository, plain := filepath.Join(userHome, "dev", "repo"), filepath.Join(userHome, "plain")
	for _, dir := range []string{filepath.Join(userHome, ".codex"), filepath.Join(repository, ".git"), filepath.Join(repository, "sub"), plain} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(userHome, ".codex", "config.toml"), "[plugins.mine]\nenabled = true\n")
	write(filepath.Join(userHome, ".codex", "hooks.json"), `{"hooks":{}}`)
	compose := func(cwd string) (string, error) {
		return launchHookOverride(nil, "/private/example/tmt",
			providerPaths{home: filepath.Join(userHome, "profile"), cwd: cwd, system: filepath.Join(userHome, "etc")}, true, false)
	}
	for _, cwd := range []string{repository, filepath.Join(repository, "sub"), plain} {
		if override, err := compose(cwd); err != nil || !strings.Contains(override, "__hook codex") {
			t.Errorf("%s: %q, %v", cwd, override, err)
		}
	}
	if _, err := compose(userHome); err != ErrHookSources {
		t.Errorf("the home directory as the project: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(repository, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(repository, ".codex", "hooks.json"), `{"hooks":{}}`)
	if _, err := compose(filepath.Join(repository, "sub")); err != ErrHookSources {
		t.Errorf("the project's own hooks: %v", err)
	}
	if err := os.Mkdir(filepath.Join(userHome, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := compose(plain); err != ErrHookSources {
		t.Errorf("a home that is the repository: %v", err)
	}
}
