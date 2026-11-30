//go:build darwin || linux

package codex

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const usageScanEntries = 4096

func readUsageSource(ctx context.Context, path string, locator *string, session string, beforeTail func(*os.Root, string)) (*usage.Source, error) {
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
	if beforeTail != nil && usage.ValidLocator(name) {
		beforeTail(root, name)
	}
	source, err := usage.ReadSource(ctx, root, name)
	if source != nil && source.Tail == nil && source.Cursor.Offset > usage.TailLimit {
		return nil, nil
	}
	return source, err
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
		dir, err := usage.OpenDir(root, current.name)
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
