package sharehost

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

func TestOnlyANameBelowADomainIsTaken(t *testing.T) {
	for text, want := range map[string]string{
		"pages.example.com":          "pages.example.com",
		"https://Pages.example.com/": "pages.example.com",
		"a.b.example.co.uk":          "a.b.example.co.uk",
		"http://pages.example.com":   "",
		"example.com":                "",
		"pages.example.com/x":        "",
		"pages.example.com:443":      "",
		"-pages.example.com":         "",
		"*.example.com":              "",
		"192.168.1.10":               "",
		"pages.example.workers.dev":  "",
		"pages.example.pages.dev":    "",
	} {
		if host, err := Host(text); host != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q %v", text, host, err)
		}
	}
}

func TestNodeHasToBeNewEnough(t *testing.T) {
	for version, want := range map[string]bool{"v22.19.0\n": true, "v22.18.9": false, "v26.15.1": true, "v20.99.0": false, "": false} {
		if newEnough(version) != want {
			t.Errorf("%q: not %v", version, want)
		}
	}
}

// What Cloudflare must never do with a page's address is off in every file that
// Wrangler reads.
func TestTheConfigurationLogsNothingAndHasOneAddress(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "site")
	worker := fstest.MapFS{"worker.mjs": {Data: []byte("w")}, "door.mjs": {Data: []byte("d")}, "access.mjs": {Data: []byte("a")}, "page.wasm": {Data: []byte("p")}, "wasm_exec.js": {Data: []byte("e")}, "build.sh": {Data: []byte("b")}, "notes.txt": {Data: []byte("n")}}
	if err := Bundle(dir, worker, map[string][]byte{"index.html": []byte("i"), "assets/app.js": []byte("a")}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"worker/build.sh", "worker/notes.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s would be uploaded: %v", name, err)
		}
	}
	for _, s := range []Site{{Host: "pages.example.com"}, {Host: "pages.example.com", Closed: true, Now: true}} {
		done, err := s.configure(dir, Secrets("the-key", &Entrants{Person: "person@example.com", Owner: "o", Agent: "a"}))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, configFile))
		if err != nil {
			t.Fatal(err)
		}
		var c struct {
			Name          string
			WorkersDev    *bool `json:"workers_dev"`
			PreviewURLs   *bool `json:"preview_urls"`
			SourceMaps    *bool `json:"upload_source_maps"`
			Logpush       *bool
			Observability struct {
				Enabled *bool
				Logs    struct {
					Enabled     *bool
					Invocations *bool `json:"invocation_logs"`
				}
				Traces struct{ Enabled *bool }
			}
			Assets struct {
				First bool `json:"run_worker_first"`
			}
		}
		if err = json.Unmarshal(raw, &c); err != nil {
			t.Fatal(err)
		}
		for name, off := range map[string]*bool{"previews": c.PreviewURLs, "source maps": c.SourceMaps, "logpush": c.Logpush, "observability": c.Observability.Enabled,
			"logs": c.Observability.Logs.Enabled, "invocations": c.Observability.Logs.Invocations, "traces": c.Observability.Traces.Enabled} {
			if off == nil || *off {
				t.Errorf("%s are not off", name)
			}
		}
		if c.Name != "tmt-pages-example-com" || c.WorkersDev == nil || *c.WorkersDev || !c.Assets.First || strings.Contains(string(raw), "the-key") || strings.Contains(string(raw), "person@example.com") {
			t.Errorf("the configuration: %s", raw)
		}
		// Nothing is asked for that is not here: another way in, or a place that
		// gets logs or data.
		var whole map[string]any
		if err = json.Unmarshal(raw, &whole); err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(whole)); !slices.Equal(got, []string{"assets", "compatibility_date", "durable_objects", "logpush", "main", "migrations", "name", "observability", "preview_urls",
			"ratelimits", "routes", "send_metrics", "streaming_tail_consumers", "tail_consumers", "upload_source_maps", "vars", "workers_dev"}) {
			t.Errorf("the configuration has other parts: %v", got)
		}
		for _, name := range []string{"tail_consumers", "streaming_tail_consumers"} {
			if list, ok := whole[name].([]any); !ok || len(list) > 0 {
				t.Errorf("%s: %v", name, whole[name])
			}
		}
		for _, name := range []string{"logs", "traces"} {
			if list, ok := whole["observability"].(map[string]any)[name].(map[string]any)["destinations"].([]any); !ok || len(list) > 0 {
				t.Errorf("%s go somewhere: %s", name, raw)
			}
		}
		if at, _ := json.Marshal(whole["routes"]); string(at) != `[{"custom_domain":true,"pattern":"pages.example.com","previews_enabled":false}]` {
			t.Errorf("the addresses: %s", at)
		}
		if bound, _ := json.Marshal(whole["durable_objects"].(map[string]any)["bindings"]); string(bound) != `[{"class_name":"Page","name":"PAGE"},{"class_name":"Index","name":"INDEX"}]` {
			t.Errorf("the bindings: %s", bound) // no script_name: no other Worker's, and none for others
		}
		secret := filepath.Join(dir, secretFile)
		if info, err := os.Stat(secret); err != nil || info.Mode().Perm() != 0600 {
			t.Errorf("the secret's file: %v", err)
		}
		if raw, err := os.ReadFile(secret); err != nil || strings.Contains(string(raw), "the-key") {
			t.Errorf("the key is in the secret's file: %v", err)
		}
		if err = done(); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(secret); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the secret's file stays: %v", err)
		}
	}
	// The empty Worker has no page, no file and no place to keep one, and nothing
	// else about it differs.
	service := Site{Host: "pages.example.com", Team: "team.cloudflareaccess.com", Audience: "tag"}
	door := service
	door.Door = true
	want := service.config()
	for _, name := range []string{"assets", "durable_objects", "migrations", "ratelimits"} {
		delete(want, name)
	}
	want["main"] = "worker/door.mjs"
	if got := door.config(); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got["vars"], object{"HOST": service.Host, "CLOSED": "false", "ACCESS_TEAM": service.Team, "ACCESS_AUD": "tag"}) {
		t.Errorf("the empty Worker: %v", got)
	}
	delete(worker, "page.wasm")
	if err := Bundle(dir, worker, nil); !errors.Is(err, ErrWorker) || !Bundled(dir) {
		t.Errorf("an incomplete Worker: %v", err)
	}
}

func TestANameIsTakenOnlyWhenNothingHasIt(t *testing.T) {
	missing := &net.DNSError{IsNotFound: true}
	broken := errors.New("no network")
	for name, c := range map[string]struct {
		server string
		known  bool
		err    error
		want   error
	}{
		"free":            {"a.ns.cloudflare.com.", false, nil, nil},
		"in use":          {"a.ns.cloudflare.com.", true, nil, ErrInUse},
		"not known":       {"a.ns.cloudflare.com.", false, broken, broken},
		"another company": {"ns.example.net.", false, nil, ErrZone},
		"no such domain":  {"", false, nil, ErrZone},
	} {
		asked := []string{}
		names := Names{func(_ context.Context, domain string) ([]string, error) {
			asked = append(asked, domain)
			if domain != "example.com" || c.server == "" {
				return nil, missing
			}
			return []string{c.server}, nil
		}, func(_ context.Context, server, host string) (bool, error) {
			if server != c.server || host != "pages.team.example.com" {
				t.Errorf("%s asked for %s", server, host)
			}
			return c.known, c.err
		}}
		if err := names.Unused(t.Context(), "pages.team.example.com"); !errors.Is(err, c.want) || c.want == nil && err != nil || !slices.Equal(asked, []string{"team.example.com", "example.com"}) {
			t.Errorf("%s: %v %v", name, err, asked)
		}
	}
	names := Names{Servers: func(context.Context, string) ([]string, error) { return nil, broken }}
	if err := names.Unused(t.Context(), "pages.example.com"); !errors.Is(err, broken) {
		t.Error(err)
	}
}
