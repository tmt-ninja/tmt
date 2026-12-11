package ops

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
)

var cacheStaging atomic.Uint64

// cacheReplace is cache::replace: create the user-only directory, then
// publish contents by renaming a fresh 0600 staging file over path.
func cacheReplace(path string, contents []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return cacheReplaceIf(path, contents, func() error { return nil })
}

// cacheReplaceIf publishes in an existing directory, calling beforePublish
// after the staging file is written and before the rename.
func cacheReplaceIf(path string, contents []byte, beforePublish func() error) error {
	// Path::with_extension: the staging name replaces the final extension.
	base := path
	if dot := strings.LastIndexByte(filepath.Base(path), '.'); dot > 0 {
		base = path[:len(path)-len(filepath.Base(path))+dot]
	}
	temporary := base + "." + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatUint(cacheStaging.Add(1)-1, 10) + ".tmp"
	file, err := os.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(contents)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = beforePublish()
	}
	if err == nil {
		err = os.Rename(temporary, path)
	}
	if err != nil {
		_ = os.Remove(temporary)
	}
	return err
}

func formatUint(n uint64) string { return strconv.FormatUint(n, 10) }
