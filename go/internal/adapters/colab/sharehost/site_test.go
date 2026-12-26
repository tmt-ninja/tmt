package sharehost

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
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
	for _, s := range []Site{{Host: "pages.example.com", Registration: 2}, {Host: "pages.example.com", Registration: 2, Closed: true}} {
		done, err := s.configure(dir, Secrets("the-key", &Entrants{Person: "person@example.com", Owner: "o"}))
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
		if !strings.Contains(string(raw), `"REGISTRATION": "2"`) || !strings.Contains(string(raw), `"mode": "immediate"`) {
			t.Errorf("an open page would go on with old settings: %s", raw)
		}
		if c.Name != "tmt-pages-example-com" || c.WorkersDev == nil || *c.WorkersDev || !c.Assets.First || strings.Contains(string(raw), "the-key") || strings.Contains(string(raw), "person@example.com") {
			t.Errorf("the configuration: %s", raw)
		}
		// Nothing is asked for that is not here: another way in, or a place that
		// gets logs or data. A route or domain would change what the person made.
		var whole map[string]any
		if err = json.Unmarshal(raw, &whole); err != nil {
			t.Fatal(err)
		}
		if got := slices.Sorted(maps.Keys(whole)); !slices.Equal(got, []string{"assets", "compatibility_date", "durable_objects", "logpush", "main", "migrations", "name", "observability", "preview_urls",
			"ratelimits", "send_metrics", "streaming_tail_consumers", "tail_consumers", "upload_source_maps", "vars", "workers_dev"}) {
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
	service := Site{Host: "pages.example.com", Team: "team.cloudflareaccess.com", Audience: "tag", Proof: "said"}
	door := service
	door.Door = true
	want := service.config()
	for _, name := range []string{"assets", "durable_objects", "migrations", "ratelimits"} {
		delete(want, name)
	}
	want["main"] = "worker/door.mjs"
	want["vars"].(object)["PROOF"] = "said"
	if got := door.config(); !reflect.DeepEqual(got, want) || !reflect.DeepEqual(got["vars"], object{"HOST": service.Host, "CLOSED": "false", "ACCESS_TEAM": service.Team, "ACCESS_AUD": "tag", "PROOF": "said"}) {
		t.Errorf("the empty Worker: %v", got)
	}
	delete(worker, "page.wasm")
	if err := Bundle(dir, worker, nil); !errors.Is(err, ErrWorker) || !Bundled(dir) {
		t.Errorf("an incomplete Worker: %v", err)
	}
}

func TestOnlyAGivenTokenThatFindsTheWorkerIsUsed(t *testing.T) {
	site := Site{Host: "pages.example.com"}
	var ran []string
	var answer error
	w := Wrangler{Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		ran = args
		return nil, answer
	}}
	for _, missing := range []string{"CLOUDFLARE_API_TOKEN", "CLOUDFLARE_ACCOUNT_ID"} {
		t.Setenv("CLOUDFLARE_API_TOKEN", "t")
		t.Setenv("CLOUDFLARE_ACCOUNT_ID", "a")
		t.Setenv(missing, "")
		if err := w.Reaches(t.Context(), "", site); !errors.Is(err, ErrToken) || ran != nil {
			t.Errorf("without %s: %v %v", missing, err, ran)
		}
	}
	t.Setenv("CLOUDFLARE_API_TOKEN", "t")
	t.Setenv("CLOUDFLARE_ACCOUNT_ID", "a")
	other := &Failed{"Authentication error [code: 10000]"}
	for _, c := range []struct{ answer, want error }{{nil, nil}, {&Failed{"does not exist [code: 10007]"}, ErrMissing}, {other, other}} {
		answer = c.answer
		if err := w.Reaches(t.Context(), "", site); !errors.Is(err, c.want) || !slices.Contains(ran, "tmt-pages-example-com") {
			t.Errorf("%v: %v %v", c.answer, err, ran)
		}
	}
}
