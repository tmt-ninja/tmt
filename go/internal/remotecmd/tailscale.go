package remotecmd

import (
	"fmt"
	"io"
	"net/netip"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
)

// tailscalePorts are the public port of the entry and its local listener, when
// Tailscale can stand in front of it. The binding has been checked, so its
// words hold nothing that a shell would read.
func tailscalePorts(b door.NetworkBinding) (public string, listen netip.AddrPort, ok bool) {
	name, public, has := strings.Cut(strings.TrimPrefix(b.PublicOrigin, "https://"), ":")
	if !has {
		public = "443"
	}
	listen, err := netip.ParseAddrPort(b.Listen)
	return public, listen, b.TLS == "proxy" && strings.HasSuffix(name, ".ts.net") && err == nil && listen.Addr().IsLoopback() && listen.Port() != 0
}

// tailscaleSteps prints how a person puts Tailscale in front of the network
// entry. Remote runs no Tailscale command and reads nothing of it.
func tailscaleSteps(out io.Writer, b door.NetworkBinding) error {
	public, listen, ok := tailscalePorts(b)
	if !ok {
		return nil
	}
	_, err := fmt.Fprintf(out, `This needs Tailscale 1.104.4 or newer, as older versions have two known faults in serve. Check yours first, and update it if it is older:
  tailscale version
With the Mac app, tailscale is /Applications/Tailscale.app/Contents/MacOS/Tailscale.
Only your own Tailscale network can reach the entry, once you run this:
  tailscale serve --bg --https=%[1]s http://%[2]s
Tailscale keeps this also after Remote stops and after a reboot, and then passes your devices on to whatever program uses port %[3]d next. So take it back when you close the entry:
  tailscale serve --https=%[1]s off
Then invite a device: tmt remote members invite <name> --role owner --confirm
`, public, listen, listen.Port())
	return err
}

// tailscaleOff follows the message that an entry is closed.
func tailscaleOff(out io.Writer, b door.NetworkBinding) error {
	public, listen, ok := tailscalePorts(b)
	if !ok {
		return nil
	}
	_, err := fmt.Fprintf(out, `If Tailscale still passes your devices on to port %d and you do not open the entry again, take that back:
  tailscale serve --https=%s off
`, listen.Port(), public)
	return err
}
