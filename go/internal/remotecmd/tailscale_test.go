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
		// The command that takes it back belongs to later, after the invitation.
		if text := out.String(); tc.want != nil && (!strings.Contains(text, "with whom you shared this machine") ||
			strings.Index(text, "members invite") > strings.Index(text, "So later, when the entry is closed")) {
			t.Errorf("%s: who can reach it, or when to end it, is not said:\n%s", name, text)
		}
		for _, line := range tc.want {
			if !strings.Contains(out.String(), line) {
				t.Errorf("%s: %q is not in\n%s", name, line, out.String())
			}
		}
	}
}

// Whoever closes an entry learns that Tailscale goes on, how to look and how to
// end it, in this order.
func TestAClosedEntrySaysThatTheForwardingRuleStays(t *testing.T) {
	var out strings.Builder
	if err := reopenStep(&out, &door.NetworkBinding{Listen: "127.0.0.1:18762", PublicOrigin: "https://desk.tail-example.ts.net:8443", TLS: "proxy"}); err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(out.String(), "is closed.")
	for _, next := range []string{"Remote does not change Tailscale. A forwarding rule for this entry stays", "port 18762", "  tailscale serve status\n", "  tailscale serve --https=8443 off\n"} {
		_, after, found := strings.Cut(rest, next)
		if !found {
			t.Fatalf("%q is not said, or too early:\n%s", next, out.String())
		}
		rest = after
	}
	for _, name := range []string{"stop", "off"} {
		if !strings.Contains(commandHelp[name].Details, forwardingStays) {
			t.Errorf("the help of %s does not say it", name)
		}
	}
	out.Reset()
	if err := tailscaleOff(&out, door.NetworkBinding{Listen: "127.0.0.1:18762", PublicOrigin: "https://desk.example", TLS: "proxy"}); err != nil || out.Len() != 0 {
		t.Errorf("another proxy: %v %s", err, out.String())
	}
}
