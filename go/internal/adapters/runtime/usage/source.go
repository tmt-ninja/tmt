//go:build darwin || linux

package usage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const usageLocatorLimit = 4096
const TailLimit = 1024 * 1024

type Source struct {
	Locator string
	Cursor  core.UsageSourceCursor
	Tail    []byte
	Raw     []byte
}

// ReadSource captures a bounded tail from one admitted no-follow descriptor.
func ReadSource(ctx context.Context, root *os.Root, name string) (*Source, error) {
	if !ValidLocator(name) || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	file, err := OpenTranscript(root, name)
	if err != nil {
		return nil, nil
	}
	defer file.Close()
	info, err := sys.FingerprintFile(file)
	if err != nil || info.Size > 1<<63-1 {
		return nil, nil
	}
	end := int64(info.Size)
	start := max(0, end-TailLimit)
	tail := make([]byte, end-start)
	if _, err := io.ReadFull(io.NewSectionReader(file, start, end-start), tail); err != nil {
		return nil, nil
	}
	raw := tail
	if start > 0 {
		split := bytes.IndexByte(tail, '\n')
		if split < 0 {
			tail = nil
		} else {
			tail = tail[split+1:]
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &Source{Locator: name, Cursor: core.UsageSourceCursor{Device: info.Device, Inode: info.Inode, Offset: info.Size}, Tail: tail, Raw: raw}, nil
}

func ValidLocator(name string) bool {
	return len(name) > 0 && len(name) <= usageLocatorLimit && filepath.IsLocal(name) &&
		filepath.Clean(name) == name && filepath.Ext(name) == ".jsonl" && utf8.ValidString(name) &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

// RelativeLocator admits one native absolute hook coordinate lexically
// beneath its provider root. Reading still needs the no-follow descriptor.
func RelativeLocator(root string, sourcePath *string) *string {
	if sourcePath == nil || !filepath.IsAbs(root) || !filepath.IsAbs(*sourcePath) ||
		filepath.Clean(*sourcePath) != *sourcePath {
		return nil
	}
	relative, err := filepath.Rel(root, *sourcePath)
	if err != nil || !ValidLocator(relative) {
		return nil
	}
	return &relative
}

// OpenTranscript opens one regular JSONL leaf through its scoped directory.
func OpenTranscript(root *os.Root, name string) (*os.File, error) {
	if !ValidLocator(name) {
		return nil, errors.New("Invalid provider usage locator")
	}
	dir, err := OpenDir(root, filepath.Dir(name))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, filepath.Base(name), os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, errors.New("Provider usage source is not a regular file")
	}
	return file, nil
}

func OpenDir(root *os.Root, relative string) (*os.File, error) {
	dir, err := root.Open(".")
	if err != nil || relative == "." {
		return dir, err
	}
	for name := range strings.SplitSeq(relative, string(os.PathSeparator)) {
		child, err := sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0)
		_ = dir.Close()
		if err != nil {
			return nil, err
		}
		info, err := child.Stat()
		if err != nil || !info.IsDir() {
			_ = child.Close()
			return nil, errors.New("Provider usage directory changed")
		}
		dir = child
	}
	return dir, nil
}

// ReadScopedSource retains the verified root until the source is captured.
func ReadScopedSource(ctx context.Context, path, locator string) (*Source, error) {
	if !filepath.IsAbs(path) || !ValidLocator(locator) || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil
	}
	defer root.Close()
	return ReadSource(ctx, root, locator)
}
