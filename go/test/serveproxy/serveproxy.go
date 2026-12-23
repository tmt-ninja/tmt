// Package serveproxy stands in for `tailscale serve` in front of a Remote
// door: HTTPS on a tailnet name, one plain HTTP backend on 127.0.0.1. No
// Tailscale code, account or network takes part.
//
// The request rewrite follows ipn/ipnlocal/serve.go of tailscale.com as read
// on 2026-12-23: the incoming Host stays, X-Forwarded-* is always rewritten,
// identity headers from the client are dropped and the caller's are added.
// Owner: core-remote.
package serveproxy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

// Login is the tailnet user the stand-in names to the backend.
const Login = "owner@example.com"

type Proxy struct {
	// Name is the tailnet name; the certificate holds only this name.
	Name string
	// SPKI is the certificate's base64 public key hash, for a browser that
	// must trust exactly this test certificate.
	SPKI      string
	roots     *x509.CertPool
	listener  net.Listener
	server    *http.Server
	transport *http.Transport
	done      chan struct{}
}

// Start serves https://name and forwards to backend, an IPv4 loopback
// address with a port. The backend need not listen yet.
func Start(name, backend string) (*Proxy, error) {
	certificate, roots, err := authority(name)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	spki := sha256.Sum256(certificate.Leaf.RawSubjectPublicKeyInfo)
	p := &Proxy{Name: name, SPKI: base64.StdEncoding.EncodeToString(spki[:]), roots: roots, listener: listener, done: make(chan struct{}),
		transport: &http.Transport{ForceAttemptHTTP2: true, MaxIdleConns: 100, IdleConnTimeout: 90 * time.Second, TLSHandshakeTimeout: 10 * time.Second, ExpectContinueTimeout: time.Second}}
	quiet := log.New(io.Discard, "", 0)
	target := &url.URL{Scheme: "http", Host: backend}
	reverse := &httputil.ReverseProxy{Transport: p.transport, ErrorLog: quiet, Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(target)
		r.Out.Host = r.In.Host
		rewrite(r)
	}}
	p.server = &http.Server{ErrorLog: quiet, ReadHeaderTimeout: 10 * time.Second,
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{certificate}, NextProtos: []string{"h2", "http/1.1"}},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Best effort, as in serve: HTTP/2 always reads while it answers.
			_ = http.NewResponseController(w).EnableFullDuplex()
			reverse.ServeHTTP(w, r)
		})}
	go func() {
		defer close(p.done)
		_ = p.server.ServeTLS(listener, "", "")
	}()
	return p, nil
}

func rewrite(r *httputil.ProxyRequest) {
	h := r.Out.Header
	h.Set("X-Forwarded-Host", r.In.Host)
	h.Set("X-Forwarded-Proto", "https")
	if host, _, err := net.SplitHostPort(r.In.RemoteAddr); err == nil {
		h.Set("X-Forwarded-For", host)
	}
	for name := range h {
		switch strings.ToLower(strings.ReplaceAll(name, "_", "-")) {
		case "tailscale-user-login", "tailscale-user-name", "tailscale-user-profile-pic", "tailscale-funnel-request", "tailscale-headers-info":
			delete(h, name)
		}
	}
	h.Set("Tailscale-User-Login", Login)
	h.Set("Tailscale-User-Name", "Owner")
	h.Set("Tailscale-User-Profile-Pic", "https://example.com/owner.png")
	h.Set("Tailscale-Headers-Info", "https://tailscale.com/s/serve-headers")
}

func (p *Proxy) Origin() string { return "https://" + p.Name }

// Addr is where the stand-in listens; Name resolves nowhere else.
func (p *Proxy) Addr() string { return p.listener.Addr().String() }

// Dial opens one HTTP/1.1 TLS connection that verified the certificate.
func (p *Proxy) Dial(ctx context.Context) (*tls.Conn, error) {
	c, err := (&tls.Dialer{Config: &tls.Config{RootCAs: p.roots, ServerName: p.Name, NextProtos: []string{"http/1.1"}}}).DialContext(ctx, "tcp4", p.Addr())
	if err != nil {
		return nil, err
	}
	return c.(*tls.Conn), nil
}

// Transport reaches the stand-in for every host and trusts only its authority.
func (p *Proxy) Transport() *http.Transport {
	return &http.Transport{ForceAttemptHTTP2: true, TLSClientConfig: &tls.Config{RootCAs: p.roots, ServerName: p.Name},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp4", p.Addr())
		}}
}

// Close ends the listener and every plain connection. A tunnel ends with
// either of its two peers.
func (p *Proxy) Close() error {
	err := p.server.Close()
	<-p.done
	p.transport.CloseIdleConnections()
	return err
}

func authority(name string) (tls.Certificate, *x509.CertPool, error) {
	var none tls.Certificate
	now := time.Now()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return none, nil, err
	}
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "TMT test authority"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, rootKey.Public(), rootKey)
	if err != nil {
		return none, nil, err
	}
	if root, err = x509.ParseCertificate(rootDER); err != nil {
		return none, nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return none, nil, err
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, leaf, root, key.Public(), rootKey)
	if err != nil {
		return none, nil, err
	}
	if leaf, err = x509.ParseCertificate(der); err != nil {
		return none, nil, err
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, roots, nil
}
