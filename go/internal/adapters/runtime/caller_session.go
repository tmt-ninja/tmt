package runtime

import (
	"bytes"

	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// ProviderEnvironment is the caller's environment as a provider reads it
// (native skill_installation ProviderEnvironment): its variables, working
// directory and home.
type ProviderEnvironment struct {
	Lookup func(string) (string, bool)
	Cwd    string
	Home   string
}

// Var is a set, non-empty variable.
func (e ProviderEnvironment) Var(name string) (string, bool) {
	if e.Lookup == nil {
		return "", false
	}
	value, ok := e.Lookup(name)
	return value, ok && value != ""
}

// Resolve makes path absolute against the caller's working directory.
func (e ProviderEnvironment) Resolve(path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(e.Cwd, path)
}

// CallerHeaderLimit bounds a session's metadata header line.
const CallerHeaderLimit = 64 * 1024

// ReadCallerHeader is native runtime/caller_header.rs: the first line of one
// exact JSONL session file beneath root, read without following a linked leaf
// or blocking on a FIFO, and never past the header's newline bound.
func ReadCallerHeader(root, path string, deadline time.Time) ([]byte, bool) {
	if !filepath.IsAbs(path) || filepath.Ext(path) != ".jsonl" ||
		slices.ContainsFunc(strings.Split(path, string(filepath.Separator)), func(part string) bool {
			return part == "." || part == ".."
		}) {
		return nil, false
	}
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, false
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, false
	}
	if relative, err := filepath.Rel(canonicalRoot, canonical); err != nil || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return nil, false
	}
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	var header []byte
	chunk := make([]byte, 4096)
	for len(header) < CallerHeaderLimit {
		if !time.Now().Before(deadline) {
			return nil, false
		}
		n, err := file.Read(chunk[:min(len(chunk), CallerHeaderLimit-len(header))])
		if index := bytes.IndexByte(chunk[:n], '\n'); index >= 0 {
			return append(header, chunk[:index]...), true
		}
		header = append(header, chunk[:n]...)
		if err != nil || n == 0 {
			return nil, false
		}
	}
	return nil, false
}
