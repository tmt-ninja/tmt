package archtest

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestReleaseVersionIsPrivate(t *testing.T) {
	root := moduleRoot(t)
	for _, name := range []string{"go-native-artifact.sh", "install-local.sh"} {
		source, err := os.ReadFile(filepath.Join(root, "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		for _, helper := range []string{"release-version", "release-index-keys"} {
			if strings.Contains(string(source), helper) {
				t.Errorf("%s must not ship the private %s helper", name, helper)
			}
		}
	}
}

// The shipped tmt is the nativecompat build of cmd/tmt in the native
// tmt-cli-<target> archive; the isolated tmt-go is a development build that
// no script packs or installs from a release (Ben, 2026-12-11, #6938).
func TestOnlyTheNativeCompatibleTmtIsShipped(t *testing.T) {
	root := moduleRoot(t)
	if _, err := os.Stat(filepath.Join(root, "cmd", "tmt", "main.go")); err != nil {
		t.Fatalf("the shipped command is not cmd/tmt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "cmd", "tmt-go")); !os.IsNotExist(err) {
		t.Fatalf("cmd/tmt-go still exists (%v); the one command is cmd/tmt", err)
	}
	source, err := os.ReadFile(filepath.Join(root, "scripts", "go-native-artifact.sh"))
	if err != nil {
		t.Fatal(err)
	}
	script := string(source)
	for _, line := range []string{
		`name="tmt-cli-$target" binary=tmt tags=nativecompat doc=NATIVE-INSTALL.md`,
		`go build -trimpath -tags "$tags" \`,
		`-o "$stage/$binary" ./cmd/tmt`,
	} {
		if !strings.Contains(script, line) {
			t.Errorf("go-native-artifact.sh lacks %q", line)
		}
	}
	if regexp.MustCompile(`(?m)^[^#]*(--isolated|tmt-go-\$target|binary=tmt-go)`).MatchString(script) {
		t.Error("go-native-artifact.sh still builds an isolated tmt-go archive")
	}
	scripts, err := os.ReadDir(filepath.Join(root, "scripts"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range scripts {
		if name := entry.Name(); strings.Contains(name, "prerelease") || name == "TMT-GO-INSTALL.md" {
			t.Errorf("scripts/%s ships the isolated tmt-go", name)
		}
	}
}

// A build tag can open what a release keeps closed, such as sharing pages
// online (colabshare), so a release has nativecompat alone. A rehearsal, which is
// never published, adds its own.
func TestAReleaseIsBuiltWithoutOtherTags(t *testing.T) {
	flag := regexp.MustCompile(`-tags[ =]+(\S+)`)
	set := regexp.MustCompile(`(?:^|\s)(tags=\S+)`)
	for name, want := range map[string]struct {
		tag  string
		sets []string
	}{
		"build-colab.sh":        {tag: `nativecompat`},
		"go-native-artifact.sh": {tag: `"$tags"`, sets: []string{`tags=nativecompat`, `tags="$tags,releaserehearsal"`}},
	} {
		source, err := os.ReadFile(filepath.Join(moduleRoot(t), "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		var sets []string
		builds := 0
		for line := range strings.Lines(string(source)) {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			for _, found := range set.FindAllStringSubmatch(line, -1) {
				sets = append(sets, found[1])
			}
			for _, found := range flag.FindAllStringSubmatch(line, -1) {
				if found[1] != want.tag {
					t.Errorf("%s builds with the tags %s, want %s", name, found[1], want.tag)
				}
			}
			if strings.Contains(line, "go build ") {
				builds++
				if len(flag.FindAllString(line, -1)) != 1 {
					t.Errorf("%s has a build that does not name its tags once: %s", name, strings.TrimSpace(line))
				}
			}
			if strings.Contains(line, "GOFLAGS") {
				t.Errorf("%s changes the flags of every build: %s", name, strings.TrimSpace(line))
			}
		}
		if builds == 0 || !slices.Equal(sets, want.sets) {
			t.Errorf("%s has %d builds and sets %q, want %q", name, builds, sets, want.sets)
		}
	}
}
