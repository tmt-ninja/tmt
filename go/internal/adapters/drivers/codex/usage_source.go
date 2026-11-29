//go:build darwin || linux

package codex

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
const usageScanEntries = 4096
const usageTailLimit = 1024 * 1024

type usageSource struct {
	locator string
	cursor  usageCursor
	tail    []byte
}

// readUsageSource opens only a stored scoped locator or the unique exact
// Codex rollout. It never opens another provider's files.
func readUsageSource(ctx context.Context, path string, locator *string, session string) (*usageSource, error) {
	if ctx.Err() != nil || !filepath.IsAbs(path) {
		return nil, ctx.Err()
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil
	}
	defer root.Close()
	name := ""
	if locator != nil {
		name = *locator
	} else {
		name = findUsageRollout(ctx, root, session)
	}
	if !validUsageLocator(name) {
		return nil, ctx.Err()
	}
	file, err := openUsageFile(root, name)
	if err != nil {
		return nil, nil
	}
	defer file.Close()
	info, err := sys.FingerprintFile(file)
	if err != nil || info.Size > 1<<63-1 {
		return nil, nil
	}
	end := int64(info.Size)
	start := max(0, end-usageTailLimit)
	tail := make([]byte, end-start)
	if _, err := io.ReadFull(io.NewSectionReader(file, start, end-start), tail); err != nil {
		return nil, nil
	}
	if start > 0 {
		split := bytes.IndexByte(tail, '\n')
		if split < 0 {
			return nil, nil
		}
		tail = tail[split+1:]
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return &usageSource{locator: name, cursor: usageCursor{Device: info.Device, Inode: info.Inode, Offset: info.Size}, tail: tail}, nil
}

func validUsageLocator(name string) bool {
	return len(name) > 0 && len(name) <= usageLocatorLimit && filepath.IsLocal(name) &&
		filepath.Clean(name) == name && filepath.Ext(name) == ".jsonl" && utf8.ValidString(name) &&
		!strings.ContainsFunc(name, unicode.IsControl)
}

func openUsageFile(root *os.Root, name string) (*os.File, error) {
	dir, err := openUsageDir(root, filepath.Dir(name))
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
		return nil, errors.New("Codex usage source is not a regular file")
	}
	return file, nil
}

func openUsageDir(root *os.Root, relative string) (*os.File, error) {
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
			return nil, errors.New("Codex usage directory changed")
		}
		dir = child
	}
	return dir, nil
}

type usageDirectory struct {
	name  string
	depth int
}

// Native runtime/sampling.rs::codex_turn searches at most 4096 entries,
// skips links and refuses ambiguous exact session names.
func findUsageRollout(ctx context.Context, root *os.Root, session string) string {
	if !core.ValidUUID(session) {
		return ""
	}
	pending := []usageDirectory{{name: "."}}
	suffix := "-" + session + ".jsonl"
	left := usageScanEntries
	found := ""
	for len(pending) > 0 && ctx.Err() == nil {
		last := len(pending) - 1
		current := pending[last]
		pending = pending[:last]
		dir, err := openUsageDir(root, current.name)
		if err != nil {
			return ""
		}
		done := false
		for !done {
			rows, err := dir.ReadDir(64)
			done = err == io.EOF
			if err != nil && !done {
				_ = dir.Close()
				return ""
			}
			for _, row := range rows {
				left--
				if left < 0 || ctx.Err() != nil {
					_ = dir.Close()
					return ""
				}
				name := row.Name()
				switch {
				case row.IsDir() && current.depth < 3:
					pending = append(pending, usageDirectory{filepath.Join(current.name, name), current.depth + 1})
				case row.Type().IsRegular() && strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, suffix):
					if found != "" {
						_ = dir.Close()
						return ""
					}
					found = filepath.Join(current.name, name)
				}
			}
		}
		_ = dir.Close()
	}
	if ctx.Err() != nil {
		return ""
	}
	return found
}
