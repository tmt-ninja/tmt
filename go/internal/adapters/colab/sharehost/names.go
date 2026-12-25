package sharehost

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

var (
	// ErrZone reports a name whose domain is not at Cloudflare.
	ErrZone = errors.New("the domain is not at Cloudflare")
	// ErrInUse reports a name that something uses already.
	ErrInUse = errors.New("the name is in use")
)

// Names asks the DNS. Both are replaced in tests.
type Names struct {
	// Servers are the name servers of a domain.
	Servers func(ctx context.Context, domain string) ([]string, error)
	// Known asks one of them for all that it knows of a name.
	Known func(ctx context.Context, server, name string) (bool, error)
}

// Unused reports whether nothing has this name yet. Run by a program, Wrangler
// replaces the record of a name that is in use, and does not ask. The domain's own
// servers are asked, so that no other one remembers for a while that it is missing.
func (n Names) Unused(ctx context.Context, host string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for _, domain, _ := strings.Cut(host, "."); strings.Contains(domain, "."); _, domain, _ = strings.Cut(domain, ".") {
		servers, err := n.Servers(ctx, domain)
		if absent(err) || err == nil && len(servers) == 0 {
			continue
		}
		if err != nil {
			return err
		}
		if !strings.HasSuffix(strings.TrimSuffix(servers[0], "."), ".ns.cloudflare.com") {
			return ErrZone
		}
		known, err := n.Known(ctx, servers[0], host)
		if err == nil && known {
			err = ErrInUse
		}
		return err
	}
	return ErrZone
}

func absent(err error) bool {
	var dns *net.DNSError
	return errors.As(err, &dns) && dns.IsNotFound
}

// DNS is the real one. A name ends in a dot, so that nothing is added to it.
var DNS = Names{
	Servers: func(ctx context.Context, domain string) (names []string, err error) {
		found, err := (&net.Resolver{PreferGo: true}).LookupNS(ctx, domain+".")
		for _, one := range found {
			names = append(names, one.Host)
		}
		return names, err
	},
	Known: func(ctx context.Context, server, name string) (bool, error) {
		at := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, net.JoinHostPort(strings.TrimSuffix(server, "."), "53"))
		}}
		name += "."
		for kind, look := range map[string]func() error{
			"address": func() error { _, err := at.LookupHost(ctx, name); return err },
			"MX":      func() error { _, err := at.LookupMX(ctx, name); return err },
			"TXT":     func() error { _, err := at.LookupTXT(ctx, name); return err },
			"NS":      func() error { _, err := at.LookupNS(ctx, name); return err },
		} {
			switch err := look(); {
			case err == nil:
				return true, nil
			case !absent(err):
				return false, fmt.Errorf("%s of %s: %w", kind, name, err)
			}
		}
		return false, nil
	},
}
