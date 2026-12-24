package door

import (
	"fmt"
	"strings"
	"testing"
)

func TestAnotherLoopbackPortSaysWhatToDo(t *testing.T) {
	d, s := fixture(t)
	start(t, d, s)
	port := d.Addr().Port
	other := port%65535 + 1
	get := func(host, fields string) (string, string) {
		t.Helper()
		return split(t, exchange(t, d, strings.Replace(request(d, "GET", "/colab/?mark=from-the-request", fields, ""), "Host: "+d.host, "Host: "+host, 1), 400))
	}
	const accept = "Accept: text/html,application/xhtml+xml\r\n"
	tunnel := fmt.Sprintf("ssh -L %[1]d:127.0.0.1:%[1]d", port)
	for _, host := range []string{fmt.Sprint("127.0.0.1:", other), fmt.Sprint("localhost:", other), fmt.Sprint("[::1]:", other), "localhost"} {
		head, body := get(host, accept)
		lower := strings.ToLower(head)
		if !strings.Contains(lower, "content-type: text/html") || !strings.Contains(body, tunnel) || !strings.Contains(body, "tmt remote serve --port") {
			t.Errorf("%s: page = %s\n%s", host, head, body)
		}
		for _, no := range []string{"set-cookie", "access-control-", "script-src"} {
			if strings.Contains(lower, no) {
				t.Errorf("%s: header %s in %s", host, no, head)
			}
		}
		if strings.Contains(body, "<script") || strings.Contains(body, "__TMT") || strings.Contains(body, "from-the-request") || strings.Contains(body, fmt.Sprint(other)) {
			t.Errorf("%s: the page holds more than it may:\n%s", host, body)
		}
		if head, body := get(host, ""); !strings.Contains(strings.ToLower(head), "content-type: application/json") ||
			!strings.Contains(body, `"REMOTE_OTHER_PORT"`) || !strings.Contains(body, tunnel) {
			t.Errorf("%s: API answer = %s\n%s", host, head, body)
		}
	}
	for _, host := range []string{
		fmt.Sprint("attacker.invalid:", port), fmt.Sprint("attacker.invalid:", other), fmt.Sprint("127.0.0.1.evil:", other),
		fmt.Sprint("localhost.evil:", other), fmt.Sprint("127.0.0.2:", other), "127.0.0.1:", "127.0.0.1:0", "127.0.0.1:x", "127.0.0.1:99999", fmt.Sprintf("127.0.0.1:0%d", port),
		fmt.Sprint("localhost:", port),
	} {
		if _, body := get(host, accept); body != "{}" {
			t.Errorf("%s got %q", host, body)
		}
	}
}

func TestTheNetworkEntryKeepsItsEmptyAnswer(t *testing.T) {
	d, err := NetworkBinding{Listen: "127.0.0.1:0", PublicOrigin: "https://door.example", TLS: "proxy", ProxyPeers: "127.0.0.1/32"}.bind()
	if err != nil {
		t.Fatal(err)
	}
	stub, s := fixture(t)
	stub.Close()
	start(t, d, permissive{Site: s})
	for _, host := range []string{"127.0.0.1:1", "localhost:1", "[::1]:1", d.Addr().String()} {
		reply := networkExchange(t, d, strings.Replace(request(d, "GET", "/", "Accept: text/html\r\n", ""), "Host: "+d.host, "Host: "+host, 1))
		if !strings.HasPrefix(reply, "HTTP/1.1 400 ") || !strings.HasSuffix(reply, "\r\n\r\n{}") {
			t.Errorf("%s got %q", host, reply)
		}
	}
}
