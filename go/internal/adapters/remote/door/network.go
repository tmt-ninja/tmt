package door

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// NetworkBinding selects one trusted TLS boundary for a single public origin.
type NetworkBinding struct {
	Listen       string `json:"listen"`
	PublicOrigin string `json:"publicOrigin"`
	TLS          string `json:"tls"`
	Cert         string `json:"cert,omitzero"`
	Key          string `json:"key,omitzero"`
	ProxyPeers   string `json:"proxyPeers,omitzero"`
	// ChangeOrigin is one person's choice for one start and is never kept.
	ChangeOrigin bool `json:"-"`
}

const PreAuthSlots = 8

func invalidBinding(why string) error {
	return remoteprotocol.NewError("REMOTE_BINDING_INVALID", "Remote did not start: "+why)
}

// Check reports whether the options make one binding. It opens nothing. A binding
// that passes can be shown to a person as a command.
func (b NetworkBinding) Check() error {
	_, _, err := b.parse()
	return err
}

func (b NetworkBinding) parse() (listen netip.AddrPort, peers []netip.Prefix, err error) {
	listen, err = netip.ParseAddrPort(b.Listen)
	if err != nil || listen.Addr().Zone() != "" {
		return listen, nil, invalidBinding("--listen needs an IP address and a port, for example --listen 127.0.0.1:8443.")
	}
	if !remoteprotocol.NetworkOrigin(b.PublicOrigin) {
		return listen, nil, invalidBinding("--public-origin needs the exact HTTPS address that browsers open, without a path, for example --public-origin https://desk.example.")
	}
	switch b.TLS {
	case "direct":
		if b.ProxyPeers != "" || b.Cert == "" || b.Key == "" {
			return listen, nil, invalidBinding("--tls direct needs --tls-cert <path> and --tls-key <path>, and no --proxy-peers.")
		}
		if strings.HasPrefix(b.Cert, "--") || strings.HasPrefix(b.Key, "--") {
			return listen, nil, invalidBinding("the paths of --tls-cert and --tls-key cannot begin with two hyphens. Write ./ before such a name.")
		}
		if strings.ContainsFunc(b.Cert+b.Key, func(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf) }) {
			return listen, nil, invalidBinding("the paths of --tls-cert and --tls-key hold a character that a terminal does not show. Rename the file or its folder.")
		}
	case "proxy":
		if b.Cert != "" || b.Key != "" {
			return listen, nil, invalidBinding("--tls proxy takes no --tls-cert and no --tls-key, because the proxy holds the certificate.")
		}
		for _, raw := range strings.Split(b.ProxyPeers, ",") {
			peer, err := netip.ParsePrefix(raw)
			if err != nil || peer.Masked() != peer || peer.Addr().Is4In6() {
				return listen, nil, invalidBinding("--tls proxy needs the addresses of the proxy, for example --proxy-peers 127.0.0.1/32.")
			}
			peers = append(peers, peer)
		}
	default:
		return listen, nil, invalidBinding("say who ends TLS: --tls proxy --proxy-peers <cidrs>, or --tls direct --tls-cert <path> --tls-key <path>.")
	}
	return listen, peers, nil
}

func (b NetworkBinding) bind() (*Door, error) {
	addr, peers, err := b.parse()
	if err != nil {
		return nil, err
	}
	d := &Door{Origin: b.PublicOrigin, host: strings.TrimPrefix(b.PublicOrigin, "https://"), budget: &budget{}, preAuth: make(chan struct{}, PreAuthSlots), peers: peers}
	if b.TLS == "direct" {
		badKey := invalidBinding("the file of --tls-key is not a readable private key that belongs only to you. If it is the right file, run chmod 600 on it.")
		badCert := invalidBinding("the file of --tls-cert is not a readable certificate that belongs to the private key.")
		load := func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			file, err := os.Open(b.Key)
			if err != nil {
				return nil, badKey
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
				return nil, badKey
			}
			const maxPEM = 1 << 20
			if info.Size() > maxPEM {
				return nil, badKey
			}
			key, err := io.ReadAll(io.LimitReader(file, maxPEM+1))
			if err != nil || len(key) > maxPEM {
				return nil, badKey
			}
			defer clear(key)
			chain, err := os.Open(b.Cert)
			if err != nil {
				return nil, badCert
			}
			defer chain.Close()
			data, err := io.ReadAll(io.LimitReader(chain, maxPEM+1))
			if err != nil || len(data) > maxPEM {
				return nil, badCert
			}
			cert, err := tls.X509KeyPair(data, key)
			if err != nil {
				return nil, badCert
			}
			return &cert, nil
		}
		if _, err := load(nil); err != nil {
			return nil, err
		}
		d.tlsConfig = &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: load, SessionTicketsDisabled: true}
	}
	d.listener, err = net.ListenTCP("tcp", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		return nil, remoteprotocol.NewError("REMOTE_BIND_FAILED", "Remote did not start, because it cannot listen on "+b.Listen+": "+reason(err)+". Free that address or choose another one with --listen <ip:port>.")
	}
	return d, nil
}

// reason is the system's own words for a failed listen, without the address.
func reason(err error) string {
	var call *os.SyscallError
	if errors.As(err, &call) {
		return call.Err.Error()
	}
	return "the system refused it"
}

func (d *Door) allows(peer netip.Addr) bool {
	if len(d.peers) == 0 {
		return true
	}
	for _, prefix := range d.peers {
		if prefix.Contains(peer.Unmap()) {
			return true
		}
	}
	return false
}

type connection interface {
	net.Conn
	CloseWrite() error
}
