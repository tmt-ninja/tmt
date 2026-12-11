package sys

import (
	"bytes"
	"testing"
)

func TestVnodeCwdRequiresExactResponseAndTerminatedPath(t *testing.T) {
	var result [vnodePathInfoSize]byte
	copy(result[vnodeCwdOffset:], "/work/project")
	for _, size := range []uintptr{0, vnodePathInfoSize - 1, vnodePathInfoSize + 1} {
		if path, ok := decodeVnodeCwd(&result, size); ok || path != "" {
			t.Fatalf("response size %d returned %q", size, path)
		}
	}
	if path, ok := decodeVnodeCwd(&result, vnodePathInfoSize); !ok || path != "/work/project" {
		t.Fatalf("exact response = %q, %t", path, ok)
	}
	for _, text := range [][]byte{[]byte("relative"), {'/', 0xff}, {}} {
		clear(result[:])
		copy(result[vnodeCwdOffset:], text)
		if path, ok := decodeVnodeCwd(&result, vnodePathInfoSize); ok || path != "" {
			t.Fatalf("invalid cwd %q returned %q", text, path)
		}
	}
	copy(result[vnodeCwdOffset:], bytes.Repeat([]byte{'x'}, vnodePathSize))
	if path, ok := decodeVnodeCwd(&result, vnodePathInfoSize); ok || path != "" {
		t.Fatalf("unterminated cwd = %q", path)
	}
}
