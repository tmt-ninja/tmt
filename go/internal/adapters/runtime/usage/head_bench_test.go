//go:build darwin || linux

package usage

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// BenchmarkScanHead measures the per-sample cost of a head scan over a 64 MiB
// delta of mostly non-metadata lines, the worst real shape seen (a 70 MiB turn).
func BenchmarkScanHead(b *testing.B) {
	line := `{"type":"response_item","payload":{"text":"` + strings.Repeat("x", 4000) + `"}}` + "\n"
	meta := `{"type":"event_msg","payload":{"type":"token_count"}}` + "\n"
	var body bytes.Buffer
	for body.Len() < 64<<20 {
		body.WriteString(line)
		body.WriteString(meta)
	}
	path := filepath.Join(b.TempDir(), "x.jsonl")
	if err := os.WriteFile(path, body.Bytes(), 0o600); err != nil {
		b.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer file.Close()
	keep := func(l []byte) HeadKeep {
		if bytes.Contains(l, []byte(`"token_count"`)) {
			return HeadRetain
		}
		return HeadDrop
	}
	b.SetBytes(int64(body.Len()))
	for b.Loop() {
		if scan := scanHead(b.Context(), file, 0, uint64(body.Len()), keep); !scan.Done {
			b.Fatal("scan not done")
		}
	}
}
