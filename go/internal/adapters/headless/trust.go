//go:build darwin || linux

package headless

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// trustPlaces are the folders whose trust counts for a start in folder, as
// Codex reads its own list: the folder, the root of its repository, and for a
// linked worktree the root of the main one.
func trustPlaces(folder string) []string {
	places := []string{folder}
	if real, err := filepath.EvalSymlinks(folder); err == nil && real != folder {
		places = append(places, real)
		folder = real
	}
	for at := folder; ; at = filepath.Dir(at) {
		info, err := os.Lstat(filepath.Join(at, ".git"))
		if err == nil {
			places = append(places, at)
			if info.Mode().IsRegular() {
				if main := mainWorktree(at); main != "" {
					places = append(places, main)
				}
			}
			return places
		}
		if at == filepath.Dir(at) {
			return places
		}
	}
}

// mainWorktree follows "gitdir: <main>/.git/worktrees/<name>".
// The main worktree has to name root as well.
func mainWorktree(root string) string {
	dir, ok := strings.CutPrefix(shortText(filepath.Join(root, ".git")), "gitdir: ")
	if !ok {
		return ""
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	worktrees := filepath.Dir(dir)
	if common := filepath.Dir(worktrees); filepath.Base(worktrees) == "worktrees" && filepath.Base(common) == ".git" &&
		sameFile(shortText(filepath.Join(dir, "gitdir")), filepath.Join(root, ".git")) {
		return filepath.Dir(common)
	}
	return ""
}

func sameFile(one, other string) bool {
	a, errA := os.Stat(one)
	b, errB := os.Stat(other)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

// shortText is the one line of a small file, or empty.
func shortText(path string) string {
	const limit = 8192
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	text, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || len(text) > limit {
		return ""
	}
	return strings.TrimSpace(string(text))
}
