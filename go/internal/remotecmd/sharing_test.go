//go:build colabshare

package remotecmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/line"
)

func TestSharingTargetIsOneServiceInUse(t *testing.T) {
	local := shares.Workspace{Name: "here", Address: "http://127.0.0.1:1", Key: "k"}
	a, b := hostedService("a", "https://a.example.com"), hostedService("b", "https://b.example.com")
	with := func(change func(*shares.Workspace)) []shares.Workspace {
		w := hostedService("a", "https://a.example.com")
		change(&w)
		return []shares.Workspace{w}
	}
	for name, c := range map[string]struct {
		list []shares.Workspace
		main string
		want string
	}{
		"nothing":             {nil, "", ""},
		"only a local one":    {[]shares.Workspace{local}, "here", ""},
		"the default":         {[]shares.Workspace{a, b}, "b", "https://b.example.com"},
		"the only hosted one": {[]shares.Workspace{local, a}, "here", "https://a.example.com"},
		"two, none chosen":    {[]shares.Workspace{local, a, b}, "here", ""},
		"shut down":           {with(func(w *shares.Workspace) { w.Closed = true }), "a", ""},
		"not made":            {with(func(w *shares.Workspace) { w.Unmade = true }), "a", ""},
		"a key on its way":    {with(func(w *shares.Workspace) { w.Next = "n" }), "a", ""},
		"taken over, not yet": {with(func(w *shares.Workspace) { w.Takes = true }), "a", ""},
		"no registration":     {with(func(w *shares.Workspace) { w.Registration = 0 }), "a", ""},
		"no sign-in":          {with(func(w *shares.Workspace) { w.Access = nil }), "a", ""},
		"sign-in not proven":  {with(func(w *shares.Workspace) { w.Access.Proven = false }), "a", ""},
		"not over TLS":        {with(func(w *shares.Workspace) { w.Address = "http://a.example.com" }), "a", ""},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if c.list != nil {
				store(t, root, shares.Workspaces{List: c.list, Default: c.main})
			}
			got, err := sharingTarget(root)
			if c.want == "" {
				if !errors.Is(err, line.ErrNone) {
					t.Errorf("target %v: %v", got, err)
				}
				return
			}
			key := "key-" + strings.TrimSuffix(strings.TrimPrefix(c.want, "https://"), ".example.com")
			if want := (line.Target{Address: c.want, Owner: key, Registration: 7, Client: "client", Secret: "secret"}); err != nil || got != want {
				t.Errorf("target %v: %v", got, err)
			}
		})
	}
	root := t.TempDir()
	store(t, root, shares.Workspaces{})
	if err := os.WriteFile(filepath.Join(root, "colab", "shares.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := sharingTarget(root); err == nil || errors.Is(err, line.ErrNone) {
		t.Errorf("a damaged list: %v", err)
	}
}

// The program opens one connection for all shared pages, and Off ends it.
func TestExecutableHoldsOneLineUntilOff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	w := newLineWorld(t, ctx, "nativecompat,colabshare")
	w.run(true, "serve", "--background", "--json")
	select {
	case <-w.came:
	case <-ctx.Done():
		t.Fatal("no line")
	}
	if got := checkDocument(t, w.run(true, "status", "--json")).text("sharing"); got != "trying" {
		t.Errorf("status says %q", got)
	}
	if got := w.run(true, "status"); !strings.Contains(got, "Online sharing: not connected now") || strings.Contains(got, "secret") {
		t.Errorf("status = %s", got)
	}
	// Extensions read this form strictly.
	if machine := checkDocument(t, w.run(true, "status", "--machine", "--json")); len(machine) != 4 {
		t.Errorf("machine status = %v", machine)
	}
	if n := w.opened.Load(); n != 1 {
		t.Errorf("%d connections for 32 pages", n)
	}
	w.run(true, "off", "--json")
	for end := time.Now().Add(5 * time.Second); w.open.Load() != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the line outlived Off")
		}
	}
	if n := w.opened.Load(); n != 1 {
		t.Errorf("%d connections after Off", n)
	}
}
