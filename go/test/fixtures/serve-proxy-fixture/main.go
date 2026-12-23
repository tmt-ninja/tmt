// serve-proxy-fixture runs the `tailscale serve` stand-in for a browser test.
// It prints one JSON line and ends when its standard input closes, so it
// cannot outlive the test that started it.
package main

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"os"

	"github.com/tmt-ninja/tmt/go/test/serveproxy"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 3 {
		return fmt.Errorf("usage: serve-proxy-fixture <tailnet-name> <127.0.0.1:port>")
	}
	proxy, err := serveproxy.Start(os.Args[1], os.Args[2])
	if err != nil {
		return err
	}
	ready, err := json.Marshal(map[string]string{"origin": proxy.Origin(), "address": proxy.Addr(), "spki": proxy.SPKI}, json.Deterministic(true))
	if err != nil {
		return err
	}
	fmt.Println(string(ready))
	_, _ = io.Copy(io.Discard, os.Stdin)
	return proxy.Close()
}
