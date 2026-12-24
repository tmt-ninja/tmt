package remotecmd

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
)

func TestTailscaleSteps(t *testing.T) {
	for name, tc := range map[string]struct {
		binding door.NetworkBinding
		want    []string
	}{
		"a port of its own": {door.NetworkBinding{Listen: "127.0.0.1:18762", PublicOrigin: "https://desk.tail-example.ts.net:8443", TLS: "proxy"},
			[]string{"  tailscale serve --bg --https=8443 http://127.0.0.1:18762\n", "  tailscale serve --https=8443 off\n"}},
		"the usual port": {door.NetworkBinding{Listen: "[::1]:18762", PublicOrigin: "https://desk.tail-example.ts.net", TLS: "proxy"},
			[]string{"  tailscale serve --bg --https=443 http://[::1]:18762\n", "  tailscale serve --https=443 off\n"}},
		"another proxy":        {door.NetworkBinding{Listen: "127.0.0.1:18762", PublicOrigin: "https://desk.example", TLS: "proxy"}, nil},
		"TLS of its own":       {door.NetworkBinding{Listen: "127.0.0.1:18762", PublicOrigin: "https://desk.tail-example.ts.net", TLS: "direct"}, nil},
		"an open address":      {door.NetworkBinding{Listen: "0.0.0.0:18762", PublicOrigin: "https://desk.tail-example.ts.net", TLS: "proxy"}, nil},
		"a port by the system": {door.NetworkBinding{Listen: "127.0.0.1:0", PublicOrigin: "https://desk.tail-example.ts.net", TLS: "proxy"}, nil},
	} {
		var out strings.Builder
		if err := tailscaleSteps(&out, tc.binding); err != nil {
			t.Fatal(err)
		}
		if tc.want == nil && out.Len() != 0 {
			t.Errorf("%s: %s", name, out.String())
		}
		if text := out.String(); tc.want != nil && (!strings.HasPrefix(text, "This needs Tailscale 1.104.4 or newer") ||
			strings.Index(text, "  tailscale version\n") > strings.Index(text, "  tailscale serve")) {
			t.Errorf("%s: the version does not come first:\n%s", name, text)
		}
		for _, line := range tc.want {
			if !strings.Contains(out.String(), line) {
				t.Errorf("%s: %q is not in\n%s", name, line, out.String())
			}
		}
	}
}
