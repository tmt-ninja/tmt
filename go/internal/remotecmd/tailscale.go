package remotecmd

import (
	"fmt"
	"io"
	"net/netip"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
)

// tailscaleSteps prints how a person puts Tailscale in front of the network
// entry. Remote runs no Tailscale command and reads nothing of it. The binding
// has been checked, so its words hold nothing that a shell would read.
func tailscaleSteps(out io.Writer, b door.NetworkBinding) error {
	name, port, has := strings.Cut(strings.TrimPrefix(b.PublicOrigin, "https://"), ":")
	if !has {
		port = "443"
	}
	listen, err := netip.ParseAddrPort(b.Listen)
	if b.TLS != "proxy" || !strings.HasSuffix(name, ".ts.net") || err != nil || !listen.Addr().IsLoopback() || listen.Port() == 0 {
		return nil
	}
	_, err = fmt.Fprintf(out, `Only your own Tailscale network can reach it, once you run this:
  tailscale serve --bg --https=%[1]s http://%[2]s
It stays on after a reboot. To take it back:
  tailscale serve --https=%[1]s off
With the Mac app, tailscale is /Applications/Tailscale.app/Contents/MacOS/Tailscale.
Then invite a device: tmt remote members invite <name> --role owner --confirm
`, port, listen)
	return err
}
