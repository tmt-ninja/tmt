package install

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

func TestNativeHandoffAdmitsOnlyTheStrictCurrentLayoutWire(t *testing.T) {
	request := nativeHandoffRequest{
		Protocol: NativeHandoffVersion, Archive: "/private/archive.tar.gz", Manifest: "/private/manifest.json",
		Prefix: "/private/installation", Target: "aarch64-apple-darwin", Version: "1.2.3-alpha.4",
		ArchiveSHA256: strings.Repeat("a", 64), ManifestSHA256: strings.Repeat("b", 64),
		Channel: release.NativeAlpha, Pin: "preserve",
		ExpectedCurrent: "8faaf368-2d20-4720-aa0f-7731aa7dbf54", ReleaseID: 42,
	}
	valid, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if parsed, err := decodeNativeHandoff(valid); err != nil || parsed != request {
		t.Fatalf("handoff request = %+v, %v", parsed, err)
	}
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"legacy namespace protocol", bytes.Replace(valid, []byte(`"protocol":3`), []byte(`"protocol":1`), 1)},
		{"unknown field", append([]byte(`{"extra":true,`), valid[1:]...)},
		{"duplicate protocol", append([]byte(`{"protocol":3,`), valid[1:]...)},
		{"relative prefix", bytes.Replace(valid, []byte(`"/private/installation"`), []byte(`"relative"`), 1)},
		{"invalid pin", bytes.Replace(valid, []byte(`"preserve"`), []byte(`"unset"`), 1)},
		{"invalid receipt", bytes.Replace(valid, []byte(request.ExpectedCurrent), []byte("wrong"), 1)},
		{"oversized", append(bytes.Repeat([]byte(" "), NativeHandoffLimit), valid...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if installation, err := InstallNativeHandoff(t.Context(), tc.body); err == nil || installation != nil {
				t.Fatalf("invalid handoff = %+v, %v", installation, err)
			}
		})
	}
}

func TestNativeHandoffReusesTheInstalledPinPolicy(t *testing.T) {
	current := release.NativeInstalledVersion{
		Version: "1.2.3-alpha.4", Channel: release.NativeAlpha, PinnedVersion: "1.2.3-alpha.4",
	}
	request := nativeHandoffRequest{Version: "1.2.3-alpha.5", Channel: release.NativeAlpha, Pin: "preserve"}
	if _, err := request.selection(current); err == nil {
		t.Fatal("a preserved older pin admitted a different candidate")
	}
	retained := request
	retained.Version = current.Version
	selection, err := retained.selection(current)
	if err != nil || selection.SkippedPinned || selection.Exact != current.Version {
		t.Fatalf("preserved pin skipped the transferred archive check: %+v, %v", selection, err)
	}
	for _, pin := range []string{"clear", "pin"} {
		request.Pin = pin
		selection, err := request.selection(current)
		if err != nil {
			t.Fatal(err)
		}
		next, err := selection.Plan(current, request.Version)
		want := ""
		if pin == "pin" {
			want = request.Version
		}
		if err != nil || next.PinnedVersion != want || next.Version != request.Version {
			t.Fatalf("%s planned %+v, %v", pin, next, err)
		}
	}
}
