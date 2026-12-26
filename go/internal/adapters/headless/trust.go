//go:build darwin || linux

package headless

import (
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
func mainWorktree(root string) string {
	link, err := os.ReadFile(filepath.Join(root, ".git"))
	if err != nil || len(link) > 8192 {
		return ""
	}
	dir, ok := strings.CutPrefix(strings.TrimSpace(string(link)), "gitdir: ")
	if !ok {
		return ""
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(root, dir)
	}
	worktrees := filepath.Dir(dir)
	if common := filepath.Dir(worktrees); filepath.Base(worktrees) == "worktrees" && filepath.Base(common) == ".git" {
		return filepath.Dir(common)
	}
	return ""
}
