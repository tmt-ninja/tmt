package release

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// rustShapedExecutable is the header of an executable image without Go
// build information, as the Rust CLI's archives carry: Mach-O for darwin,
// ELF for linux, of the given kind and CPU.
func rustShapedExecutable(goos, goarch string, executable bool) []byte {
	var out bytes.Buffer
	le := binary.LittleEndian
	if goos == "darwin" {
		cpu := map[string]uint32{"arm64": 0x0100000c, "amd64": 0x01000007}[goarch]
		kind := uint32(2) // MH_EXECUTE
		if !executable {
			kind = 1 // MH_OBJECT
		}
		for _, word := range []uint32{0xfeedfacf, cpu, 0, kind, 0, 0, 0, 0} {
			_ = binary.Write(&out, le, word)
		}
		return out.Bytes()
	}
	machine := map[string]uint16{"arm64": 183, "amd64": 62}[goarch]
	kind := uint16(3) // ET_DYN, a static-pie Rust executable
	if !executable {
		kind = 1 // ET_REL
	}
	out.Write([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	out.Write(make([]byte, 9))
	_ = binary.Write(&out, le, kind)
	_ = binary.Write(&out, le, machine)
	_ = binary.Write(&out, le, uint32(1))
	_ = binary.Write(&out, le, [3]uint64{})
	_ = binary.Write(&out, le, uint32(0))
	for _, half := range []uint16{64, 56, 0, 64, 0, 0} {
		_ = binary.Write(&out, le, half)
	}
	return out.Bytes()
}

// The shipped tmt installs, keeps and upgrades from a Rust CLI release for
// this target (rollback, #6938); the isolated build never does, and no build
// accepts another CPU, a non-executable image or bytes that are no image.
func TestNativeCLIExecutableAdmitsTheRustCLIOnlyForThisTarget(t *testing.T) {
	const refused = "does not contain the TMT Go executable"
	other := map[string]string{"arm64": "amd64", "amd64": "arm64"}[runtime.GOARCH]
	rust := rustShapedExecutable(runtime.GOOS, runtime.GOARCH, true)
	err := CheckNativeCLIExecutable(bytes.NewReader(rust))
	if flavor.NativeCompatible && err != nil {
		t.Fatalf("Rust CLI for this target refused by the shipped build: %v", err)
	}
	if !flavor.NativeCompatible && (err == nil || !strings.Contains(err.Error(), refused)) {
		t.Fatalf("Rust CLI admitted by the isolated build: %v", err)
	}
	for name, body := range map[string][]byte{
		"other CPU":      rustShapedExecutable(runtime.GOOS, other, true),
		"not executable": rustShapedExecutable(runtime.GOOS, runtime.GOARCH, false),
		"other OS":       rustShapedExecutable(map[string]string{"darwin": "linux", "linux": "darwin"}[runtime.GOOS], runtime.GOARCH, true),
		"no image":       []byte("not Go TMT"),
	} {
		if err := CheckNativeCLIExecutable(bytes.NewReader(body)); err == nil || !strings.Contains(err.Error(), refused) {
			t.Errorf("%s admitted: %v", name, err)
		}
	}
}
