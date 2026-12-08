package clitest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CLAUDE_CONFIG_DIR alone may cross a link, and only one that stays inside
// the test's own world at every hop, so that a row can hold a linked
// configuration directory against native. Every other variable keeps the
// gate as it was: the default-root refusals compare spellings, and a link
// would walk around them.
func TestClaudeConfigDirMayCrossALinkInsideTheTestsWorldOnly(t *testing.T) {
	const refused = "temporary path crosses a symlink or non-directory"
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	home, data := filepath.Join(world, "home"), filepath.Join(world, "db")
	real := filepath.Join(world, "dotfiles", "claude")
	for _, dir := range []string{home, data, real, filepath.Join(other, "claude")} {
		must(os.MkdirAll(dir, 0700))
	}
	must(os.WriteFile(filepath.Join(world, "file"), nil, 0600))
	link := func(name, target string) string {
		t.Helper()
		path := filepath.Join(world, name)
		must(os.Symlink(target, path))
		return path
	}
	inside := link("inside", real)
	relative := link("relative", filepath.Join("dotfiles", "claude"))
	chain := link("chain", inside)
	outside := link("outside", filepath.Join(other, "claude"))
	dangling := link("dangling", filepath.Join(world, "missing"))
	file := link("to-file", filepath.Join(world, "file"))
	// It leaves the world at its first hop; the place it reaches links back.
	must(os.Symlink(real, filepath.Join(other, "back")))
	leaves := link("leaves", filepath.Join(other, "back"))
	must(os.Symlink("loop-b", filepath.Join(world, "loop-a")))
	loop := link("loop-b", "loop-a")
	parent := link("parent", "..")

	base := []string{"HOME=" + home, "TMT_HOME=" + data, "PATH=/usr/bin:/bin"}
	for _, row := range []struct {
		name, key, value string
		admitted         bool
	}{
		{"a link inside the world", "CLAUDE_CONFIG_DIR", inside, true},
		{"a relative link inside the world", "CLAUDE_CONFIG_DIR", relative, true},
		{"a path below a link inside the world", "CLAUDE_CONFIG_DIR", filepath.Join(inside, "skills"), true},
		{"a link to a link inside the world", "CLAUDE_CONFIG_DIR", chain, true},
		{"a link out of the world", "CLAUDE_CONFIG_DIR", outside, false},
		{"a dangling link", "CLAUDE_CONFIG_DIR", dangling, false},
		{"a link to a file", "CLAUDE_CONFIG_DIR", file, false},
		{"a chain that leaves and comes back", "CLAUDE_CONFIG_DIR", leaves, false},
		{"a loop", "CLAUDE_CONFIG_DIR", loop, false},
		{"a link to the directory above the world", "CLAUDE_CONFIG_DIR", filepath.Join(parent, filepath.Base(world), "dotfiles"), false},
		{"another provider home through the same link", "CODEX_HOME", inside, false},
		{"the Pi home through the same link", "PI_CODING_AGENT_DIR", inside, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			_, err := Environment(append(append([]string(nil), base...), row.key+"="+row.value))
			if row.admitted {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			if want := "Core test " + row.key + ": " + refused; err == nil || err.Error() != want {
				t.Fatalf("error = %v, want %q", err, want)
			}
		})
	}
	// The data root and HOME never come to the narrowed acceptance.
	for _, env := range [][]string{
		{"HOME=" + home, "TMT_HOME=" + inside, "PATH=/usr/bin:/bin"},
		{"HOME=" + home, "TMT_GO_HOME=" + inside, "TMT_HOME=" + data, "PATH=/usr/bin:/bin"},
		{"HOME=" + inside, "TMT_HOME=" + data, "PATH=/usr/bin:/bin"},
		{"HOME=" + home, "TMT_HOME=" + data, "XDG_CONFIG_HOME=" + inside, "PATH=/usr/bin:/bin"},
	} {
		if _, err := Environment(env); err == nil || !strings.HasSuffix(err.Error(), refused) {
			t.Fatalf("%v through a link inside the world = %v, want it refused", env[:2], err)
		}
	}
}

// A HOME directly below a system temporary directory makes that whole
// directory the "world": the acceptance does not apply there, or it would
// admit a link to anything any process keeps in the temporary directory.
func TestClaudeConfigDirLinkIsRefusedWhenTheWorldIsTheTemporaryDirectory(t *testing.T) {
	base, err := filepath.EvalSymlinks(tempBase)
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.MkdirTemp(base, "clitest-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	target, err := os.MkdirTemp(base, "clitest-claude-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(target) })
	link := target + "-link"
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(link) })
	_, err = Environment([]string{"HOME=" + home, "TMT_HOME=" + filepath.Join(home, "db"), "PATH=/usr/bin:/bin",
		"CLAUDE_CONFIG_DIR=" + link})
	if want := "Core test CLAUDE_CONFIG_DIR: temporary path crosses a symlink or non-directory"; err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
	// The same directory without the link is the gate's ordinary answer.
	if _, err := Environment([]string{"HOME=" + home, "TMT_HOME=" + filepath.Join(home, "db"), "PATH=/usr/bin:/bin",
		"CLAUDE_CONFIG_DIR=" + target}); err != nil {
		t.Fatalf("a real directory was refused: %v", err)
	}
}
