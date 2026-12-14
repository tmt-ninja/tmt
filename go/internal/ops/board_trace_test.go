package ops

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestBoardCacheTraceIsPrivateExclusiveAndBounded(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("TMT_OPS_TIMING_TRACE", "1")
	t.Setenv("TMT_OPS_TEST_KEY_TRACE", "0")
	var diagnostics bytes.Buffer
	first := OpenBoardTrace()
	defer first.Close(&diagnostics)
	path := filepath.Join(cacheDirectory("board"), "timing.jsonl")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("cache file %v %v", info, err)
	}
	second := OpenBoardTrace()
	second.Close(&diagnostics)
	if !strings.Contains(diagnostics.String(), "in use") {
		t.Fatalf("second writer: %s", diagnostics.String())
	}
	diagnostics.Reset()
	first.Close(&diagnostics)
	if err := os.Truncate(path, boardTraceLimit-1); err != nil {
		t.Fatal(err)
	}
	next := OpenBoardTrace()
	next.Stage("load", time.Now(), true)
	next.Stage("load", time.Now(), true)
	next.Close(&diagnostics)
	info, err = os.Stat(path)
	if err != nil || info.Size() != boardTraceLimit-1 || strings.Count(diagnostics.String(), "8 MiB") != 1 {
		t.Fatalf("cap: %v %v %s", info, err, diagnostics.String())
	}
}

func TestBoardTraceRefusesSymlinkAndRedactsInput(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "trace")
	link := filepath.Join(root, "link")
	if err := os.WriteFile(path, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_OPS_TIMING_TRACE", link)
	t.Setenv("TMT_OPS_TEST_KEY_TRACE", "")
	trace := OpenBoardTrace()
	trace.Stage("load", time.Now(), true)
	var diagnostics bytes.Buffer
	trace.Close(&diagnostics)
	if data, err := os.ReadFile(path); err != nil || string(data) != "untouched" || diagnostics.Len() == 0 {
		t.Fatalf("symlink: %q %v %s", data, err, diagnostics.String())
	}
	for _, owner := range []string{"Overlay", "Input"} {
		if got := traceCode(tui.CharKey('x'), owner); got != "<text>" {
			t.Errorf("%s recorded %s", owner, got)
		}
	}
}
