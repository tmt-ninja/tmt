package door

import (
	"crypto/tls"
	"io"
	"net"
	"net/netip"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// NetworkBinding selects one trusted TLS boundary for a single public origin.
type NetworkBinding struct {
	Listen, PublicOrigin, TLS, Cert, Key, ProxyPeers string
	ChangeOrigin                                     bool
}

const PreAuthSlots = 8

func (b NetworkBinding) Bind() (*Door, error) {
	invalid := remoteprotocol.NewError("REMOTE_BINDING_INVALID", "Provide --listen, an exact --public-origin and either --tls direct with a certificate and private key or --tls proxy with --proxy-peers.")
	addr, err := netip.ParseAddrPort(b.Listen)
	if err != nil || addr.Addr().Zone() != "" || !remoteprotocol.NetworkOrigin(b.PublicOrigin) {
		return nil, invalid
	}
	d := &Door{Origin: b.PublicOrigin, host: strings.TrimPrefix(b.PublicOrigin, "https://"), budget: &budget{}, preAuth: make(chan struct{}, PreAuthSlots)}
	switch b.TLS {
	case "direct":
		if b.ProxyPeers != "" || b.Cert == "" || b.Key == "" {
			return nil, invalid
		}
		load := func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			file, err := os.Open(b.Key)
			if err != nil {
				return nil, invalid
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
				return nil, invalid
			}
			const maxPEM = 1 << 20
			if info.Size() > maxPEM {
				return nil, invalid
			}
			key, err := io.ReadAll(io.LimitReader(file, maxPEM+1))
			if err != nil || len(key) > maxPEM {
				return nil, invalid
			}
			defer clear(key)
			chain, err := os.Open(b.Cert)
			if err != nil {
				return nil, invalid
			}
			defer chain.Close()
			data, err := io.ReadAll(io.LimitReader(chain, maxPEM+1))
			if err != nil || len(data) > maxPEM {
				return nil, invalid
			}
			cert, err := tls.X509KeyPair(data, key)
			if err != nil {
				return nil, invalid
			}
			return &cert, nil
		}
		if _, err := load(nil); err != nil {
			return nil, err
		}
		d.tlsConfig = &tls.Config{MinVersion: tls.VersionTLS13, GetCertificate: load, SessionTicketsDisabled: true}
	case "proxy":
		if b.Cert != "" || b.Key != "" {
			return nil, invalid
		}
		for _, raw := range strings.Split(b.ProxyPeers, ",") {
			peer, err := netip.ParsePrefix(raw)
			if err != nil || peer.Masked() != peer || peer.Addr().Is4In6() {
				return nil, invalid
			}
			d.peers = append(d.peers, peer)
		}
	default:
		return nil, invalid
	}
	d.listener, err = net.ListenTCP("tcp", net.TCPAddrFromAddrPort(addr))
	if err != nil {
		return nil, remoteprotocol.NewError("REMOTE_BIND_FAILED", "Cannot bind the configured network listener.")
	}
	return d, nil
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
