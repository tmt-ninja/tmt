package remotecmd

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

func TestRejectServeOptionsBeforeDiscovery(t *testing.T) {
	for _, words := range []string{"--foreground --background", "--worker", "--worker --background", "--port", "--port -1", "--port 65536", "--port 0 --port 0", "--json --json", "--unknown", "--port="} {
		t.Run(words, func(t *testing.T) {
			if _, err := parseServe(strings.Fields(words)); err == nil {
				t.Fatal("accepted invalid mode")
			}
		})
	}
}

// A hub is only ever behind an HTTPS proxy, and in no released build yet (#8764).
func TestAHubNeedsAProxyAndIsNotReleased(t *testing.T) {
	entry := "--hub --listen 127.0.0.1:8443 --public-origin https://hub.example "
	for _, words := range []string{"--hub", "--hub --hub", entry + "--tls direct --cert a --key b"} {
		if _, err := parseServe(strings.Fields(words)); err == nil {
			t.Errorf("accepted %s", words)
		}
	}
	o, err := parseServe(strings.Fields(entry + "--tls proxy --proxy-peers 127.0.0.1/32"))
	if networkColab != (err == nil && o.hub) {
		t.Fatalf("hub = %v, %v", o.hub, err)
	}
	var refused *remoteprotocol.Error
	if !networkColab && (!errors.As(err, &refused) || refused.Code != "REMOTE_HUB_UNAVAILABLE") {
		t.Fatal(err)
	}
}

func TestRejectUntrustedReadyBeforeAccept(t *testing.T) {
	const good = `{"address":"http://127.0.0.1:4831/r/abcdefghijklmnop","binding":"loopback-http","machineId":"00000000-0000-4000-8000-000000000001","profile":"local-v1","startupCoreCalls":2,"state":"ready","windowId":"00000000-0000-4000-8000-000000000002"}`
	for name, change := range map[string][2]string{
		"host":         {"127.0.0.1", "localhost"},
		"port zero":    {"4831", "0"},
		"overflow":     {"4831", "65536"},
		"leading zero": {"4831", "04831"},
		"origin":       {"http:", "https:"},
		"route":        {"abcdefghijklmnop", "abc"},
		"suffix":       {"mnop", "mnop/"},
		"profile":      {"local-v1", "local-v2"},
		"state":        {"ready", "pending"},
		"binding":      {"loopback-http", "tcp"},
		"calls":        {`Calls":2`, `Calls":3`},
		"machine":      {"000000000001", "a"},
		"window":       {"000000000002", "b"},
		"unknown":      {"{", `{"untrusted":true,`},
		"duplicate":    {"{", `{"state":"ready",`},
	} {
		t.Run(name, func(t *testing.T) {
			v := strings.Replace(good, change[0], change[1], 1)
			if _, err := validateReady([]byte(v)); err == nil || err.Code != "REMOTE_STARTUP_UNCONFIRMED" {
				t.Fatalf("accepted %s", v)
			}
		})
	}
	if _, err := validateReady([]byte(good)); err != nil {
		t.Fatal(err)
	}
}

func TestCoreLimitsRejectMissingOrUnsupportedBounds(t *testing.T) {
	for _, raw := range []string{`{}`,
		`{"version":2,"limits":{"inputBytes":1,"outputBytes":1}}`,
		`{"version":1,"limits":{"inputBytes":0,"outputBytes":1}}`,
		`{"version":1,"limits":{"inputBytes":1,"outputBytes":0}}`,
		`{"version":1,"limits":{"inputBytes":16777217,"outputBytes":1}}`,
		`{"version":1,"limits":{"inputBytes":1,"outputBytes":16777217}}`} {
		if _, err := inputLimit([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
