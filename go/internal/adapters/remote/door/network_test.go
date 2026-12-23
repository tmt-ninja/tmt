package door

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"encoding/pem"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func networkExchange(t *testing.T, d *Door, req string) string {
	t.Helper()
	c, err := net.DialTimeout("tcp", d.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(c, req); err != nil {
		return ""
	}
	c.(*net.TCPConn).CloseWrite()
	b, _ := io.ReadAll(c)
	return string(b)
}

func TestNetworkProxyOriginVectors(t *testing.T) {
	var vectors struct {
		Network struct {
			Origin  string   `json:"origin"`
			Outside []string `json:"outsideOrigins"`
		} `json:"network"`
	}
	raw, err := os.ReadFile("../../../../../contracts/colab-origins-v1.json")
	if err != nil || json.Unmarshal(raw, &vectors) != nil || len(vectors.Network.Outside) < 4 {
		t.Fatal("missing network vectors")
	}
	b := NetworkBinding{Listen: "127.0.0.1:0", PublicOrigin: vectors.Network.Origin, TLS: "proxy", ProxyPeers: "127.0.0.1/32"}
	d, err := b.bind()
	if err != nil {
		t.Fatal(err)
	}
	stub, s := fixture(t)
	stub.Close()
	start(t, d, permissive{Site: s})
	verify := func(method, h, status string) {
		t.Helper()
		reply := networkExchange(t, d, request(d, method, prefix+"/pair", h, ""))
		if !strings.HasPrefix(reply, "HTTP/1.1 "+status+" ") || strings.Contains(strings.ToLower(reply), "access-control-") {
			t.Fatalf("%s: %.100q", method, reply)
		}
	}
	exact := "Origin: " + b.PublicOrigin + "\r\n"
	verify("GET", "", "200")
	verify("POST", exact+"X-Forwarded-Host: ignored.example\r\nX-Forwarded-Proto: http\r\n", "200")
	verify("POST", "", "403")
	verify("OPTIONS", exact, "403")
	verify("GET", "Connection: Upgrade\r\nUpgrade: websocket\r\n", "403")
	verify("GET", exact+"Connection: Upgrade\r\nUpgrade: websocket\r\n", "200")
	for _, origin := range vectors.Network.Outside {
		verify("POST", "Origin: "+origin+"\r\n", "403")
	}
	bad := strings.Replace(request(d, "GET", "/", "X-Forwarded-Host: "+d.host+"\r\n", ""), "Host: "+d.host, "Host: other.example", 1)
	if !strings.HasPrefix(networkExchange(t, d, bad), "HTTP/1.1 400 ") {
		t.Fatal("forwarded host admitted")
	}
	b.ProxyPeers = "192.0.2.0/24"
	denied, err := b.bind()
	if err != nil {
		t.Fatal(err)
	}
	stub, s = fixture(t)
	stub.Close()
	start(t, denied, permissive{Site: s})
	if networkExchange(t, denied, request(denied, "GET", "/", "", "")) != "" {
		t.Fatal("unlisted peer parsed")
	}
	for _, origin := range []string{"https://door.example/", "https://*.example", "http://door.example", "https://door.example:443", "https://user@door.example", "https://door.example?x", "https://door.example#x", "https://127.1"} {
		if remoteprotocol.NetworkOrigin(origin) {
			t.Errorf("accepted %q", origin)
		}
	}
}

func TestNetworkDirectTLSAndReload(t *testing.T) {
	example := httptest.NewTLSServer(nil)
	cert := example.TLS.Certificates[0]
	example.Close()
	dir := t.TempDir()
	b := NetworkBinding{Listen: "127.0.0.1:0", PublicOrigin: "https://example.com", TLS: "direct", Cert: filepath.Join(dir, "cert.pem"), Key: filepath.Join(dir, "key.pem")}
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.Cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.Key, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := b.bind()
	if err != nil {
		t.Fatal(err)
	}
	stub, s := fixture(t)
	stub.Close()
	start(t, d, permissive{Site: s})
	req := request(d, "GET", "/", "", "")
	if networkExchange(t, d, req) != "" {
		t.Fatal("plaintext response")
	}
	roots := x509.NewCertPool()
	roots.AddCert(example.Certificate())
	dial := func(version uint16) (*tls.Conn, error) {
		return tls.DialWithDialer(&net.Dialer{Timeout: 3 * time.Second}, "tcp", d.Addr().String(), &tls.Config{RootCAs: roots, ServerName: "example.com", MaxVersion: version})
	}
	if c, err := dial(tls.VersionTLS12); err == nil {
		c.Close()
		t.Fatal("accepted TLS 1.2")
	}
	c, err := dial(tls.VersionTLS13)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.WriteString(c, req); err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(c)
	if err != nil || !strings.HasPrefix(string(body), "HTTP/1.1 200 ") {
		t.Fatal("TLS request", err)
	}
	// One peer that says nothing keeps its own share, and gets it back.
	c.Close()
	served := func() *tls.Conn {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			c, err := dial(tls.VersionTLS13)
			if err == nil {
				return c
			}
			if time.Now().After(deadline) {
				t.Fatal("closed connections still count", err)
			}
		}
	}
	var idle []*tls.Conn
	for range SocketsPerPeer {
		c := served()
		defer c.Close()
		idle = append(idle, c)
	}
	if c, err := dial(tls.VersionTLS13); err == nil {
		c.Close()
		t.Fatal("one peer took more than its share of the connections")
	}
	for _, c := range idle {
		c.Close()
	}
	served().Close()
	if err := os.Chmod(b.Key, 0644); err != nil {
		t.Fatal(err)
	}
	if c, err := dial(tls.VersionTLS13); err == nil {
		c.Close()
		t.Fatal("ignored key permission change")
	}
	if unsafe, err := b.bind(); err == nil {
		unsafe.Close()
		t.Fatal("accepted readable key")
	}
}
