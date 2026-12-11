package home

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
)

type nativeRootCutover struct {
	former  string
	current string
	source  fs.FileInfo
}

// classifyNativeRootCutover mirrors the read-only part of native
// config/rename.rs. The candidate carries neither executable admission nor
// permission to rename the directory.
func classifyNativeRootCutover(env Env, cwd, userHome string, stat, lstat func(string) (fs.FileInfo, error)) (*nativeRootCutover, error) {
	if explicit, _ := env("TMT_HOME"); explicit != "" {
		return nil, nil
	}
	xdg, _ := env("XDG_CONFIG_HOME")
	base := xdg
	if base == "" {
		base = filepath.Join(userHome, ".config")
	}
	if !filepath.IsAbs(base) {
		base = filepath.Join(cwd, base)
	}

	current := filepath.Join(base, "tmt")
	if _, err := lstat(current); err == nil {
		return nil, guardNativeCutoverDatabase(current, lstat)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("Cannot inspect %s: %w", current, err)
	}

	former := filepath.Join(base, "tmux-team")
	if xdg == "" {
		legacy := filepath.Join(userHome, ".tmux-team")
		exists := func(path string) bool {
			_, err := stat(path)
			return err == nil
		}
		if (exists(filepath.Join(legacy, "config.json")) && !exists(filepath.Join(former, "config.json"))) ||
			(!exists(former) && exists(legacy)) {
			former = legacy
		}
	}
	info, err := lstat(former)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, refuseNativeCutover(former, current, err)
	case !info.IsDir():
		return nil, refuseNativeCutover(former, current, errors.New("former default is not a directory"))
	}
	return &nativeRootCutover{former: former, current: current, source: info}, nil
}

func guardNativeCutoverDatabase(current string, lstat func(string) (fs.FileInfo, error)) error {
	for _, name := range nativeDatabaseNames {
		path := filepath.Join(current, name)
		if _, err := lstat(path); err == nil {
			return nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("Cannot inspect %s: %w", path, err)
		}
	}
	former := filepath.Join(filepath.Dir(current), "tmux-team")
	for _, name := range nativeDatabaseNames {
		path := filepath.Join(former, name)
		if _, err := lstat(path); err == nil {
			return fmt.Errorf("Refusing to initialize %s while the former database %s exists. Move the current Core data directory %s aside first, then move the former Core data directory %s to %s as a whole before retrying.",
				filepath.Join(current, nativeDatabaseNames[0]), path, current, former, current)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("Cannot inspect %s: %w", path, err)
		}
	}
	return nil
}

func refuseNativeCutover(former, current string, err error) error {
	return fmt.Errorf("Cannot move Core data directory %s to %s: %w. Refusing to initialize separate state.", former, current, err)
}
