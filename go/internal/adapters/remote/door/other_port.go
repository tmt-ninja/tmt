package door

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// otherPortPage has its few styles inline: the browser that sees it cannot
// load anything from this door.
var otherPortPage, otherPortPolicy = func() (string, string) {
	body := asset("other-port.html")
	_, after, ok := strings.Cut(body, "<style>")
	inline, _, closed := strings.Cut(after, "</style>")
	if !ok || !closed {
		panic("other port page")
	}
	hash := sha256.Sum256([]byte(inline))
	return body, "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(hash[:]) + "'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}()

// otherLoopbackPort reports a Host that names this computer at another port, as
// a browser sends it through a tunnel with two different numbers.
func otherLoopbackPort(host string, own int) bool {
	for _, name := range []string{"127.0.0.1", "localhost", "[::1]"} {
		rest, found := strings.CutPrefix(host, name)
		if !found {
			continue
		}
		if rest == "" {
			return own != 80
		}
		number, colon := strings.CutPrefix(rest, ":")
		port, err := strconv.ParseUint(number, 10, 16)
		return colon && err == nil && port != 0 && strconv.FormatUint(port, 10) == number && int(port) != own
	}
	return false
}

// refuseHost answers a request whose Host is not this door's. Only a person who
// came through a tunnel with another port learns why; the answer repeats nothing
// of the request. A foreign name can be a rebinding page, and the network entry
// has a name of its own: both get the empty refusal.
func (d *Door) refuseHost(host *string, method string, header http.Header) *Reply {
	port := d.Addr().Port
	if d.preAuth != nil || host == nil || !otherLoopbackPort(*host, port) {
		return Empty(400)
	}
	if method == http.MethodGet && strings.Contains(header.Get("Accept"), "text/html") {
		reply := page("text/html; charset=utf-8", strings.ReplaceAll(otherPortPage, "__TMT_PORT__", strconv.Itoa(port)), otherPortPolicy)
		reply.Status = 400
		return reply
	}
	reply := Empty(400)
	body, err := json.Marshal(map[string]any{"error": map[string]string{"code": "REMOTE_OTHER_PORT", "message": fmt.Sprintf(
		"TMT answers only at port %[1]d. A tunnel to it must use the same port on both sides: ssh -L %[1]d:127.0.0.1:%[1]d. "+
			"If that port is taken, run tmt remote stop and tmt remote serve --port with another number on the computer that runs TMT, and pair the browsers again.", port)}})
	if err == nil {
		reply.Body = body
	}
	return reply
}
