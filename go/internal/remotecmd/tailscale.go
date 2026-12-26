package remotecmd

import (
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
)

// tailscalePorts are the public port of the entry and its local listener, when
// Tailscale can stand in front of it.
func tailscalePorts(b door.NetworkBinding) (public uint16, listen netip.AddrPort, ok bool) {
	name, port, has := strings.Cut(strings.TrimPrefix(b.PublicOrigin, "https://"), ":")
	if !has {
		port = "443"
	}
	number, portErr := strconv.ParseUint(port, 10, 16)
	listen, err := netip.ParseAddrPort(b.Listen)
	return uint16(number), listen, b.TLS == "proxy" && strings.HasSuffix(name, ".ts.net") && portErr == nil && err == nil && listen.Addr().IsLoopback() && listen.Port() != 0
}

// tailscaleSteps prints how a person puts Tailscale in front of the network
// entry. Remote runs no Tailscale command and reads no version.
func tailscaleSteps(out io.Writer, b door.NetworkBinding) error {
	public, listen, ok := tailscalePorts(b)
	if !ok {
		return nil
	}
	_, err := fmt.Fprintf(out, `This needs Tailscale 1.104.4 or newer, as older versions have two known faults in serve. Check yours first, and update it if it is older:
  tailscale version
With the Mac app, tailscale is /Applications/Tailscale.app/Contents/MacOS/Tailscale.
Once you run this, the devices and people that your Tailscale rules allow can reach the entry, also people with whom you shared this machine:
  tailscale serve --bg --https=%[1]d http://%[2]s
Then invite a device: tmt remote members invite <name> --role owner --confirm
Tailscale keeps this also after Remote stops and after a reboot, and then passes connections on to whatever program uses port %[3]d next. So later, when the entry is closed, take it back:
  tailscale serve --https=%[1]d off
`, public, listen, listen.Port())
	return err
}

// tailscaleOff follows the message that an entry is closed.
func tailscaleOff(out io.Writer, b door.NetworkBinding) error {
	public, listen, ok := tailscalePorts(b)
	if !ok {
		return nil
	}
	_, err := fmt.Fprintf(out, `Remote does not change Tailscale. A forwarding rule for this entry stays, and passes connections on to whatever program uses port %d next. Look at it:
  tailscale serve status
If you do not open the entry again, take it back, then look once more:
  tailscale serve --https=%d off
`, listen.Port(), public)
	return err
}
