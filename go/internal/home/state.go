package home

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// StateDir is the user's own state folder for TMT, outside every data folder.
// env and userHome are the caller's.
func StateDir(env func(string) string, userHome string) string {
	state := filepath.Join(userHome, ".local", "state")
	if v := env("XDG_STATE_HOME"); v != "" {
		state = v
	}
	return filepath.Join(state, "tmt")
}

// Contains compares real paths, so that a link cannot lead back inside.
func Contains(folder, path string) (bool, error) {
	folder, err := RealPath(folder)
	if err != nil {
		return false, err
	}
	if path, err = RealPath(path); err != nil {
		return false, err
	}
	relative, err := filepath.Rel(folder, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)), err
}

// RealPath resolves what exists of a path and keeps the rest.
func RealPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if parent := filepath.Dir(path); errors.Is(err, os.ErrNotExist) && parent != path {
		if resolved, err = RealPath(parent); err == nil {
			resolved = filepath.Join(resolved, filepath.Base(path))
		}
	}
	return resolved, err
}
