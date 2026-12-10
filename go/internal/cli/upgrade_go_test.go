//go:build !nativecompat

package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// goReleaseFixture is a loopback GitHub: the API's release list and tag
// lookup, and release downloads, for go-v prereleases built here.
type goReleaseFixture struct {
	t         *testing.T
	target    string
	releases  []map[string]any
	assets    map[string][]byte // "<tag>/<name>"
	downloads atomic.Int32
	env       map[string]string // the source's GH_TOKEN/GITHUB_TOKEN
	mu        sync.Mutex
	auth      []string // "<host> <Authorization>" per request
}

func newGoReleaseFixture(t *testing.T) *goReleaseFixture {
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("no tmt-go target for this platform")
	}
	return &goReleaseFixture{t: t, target: target, assets: map[string][]byte{}}
}

func goArchive(t *testing.T, top string, files map[string]string) []byte {
	t.Helper()
	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: top + "/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"LICENSE", "tmt-go", "TMT-GO-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
		body, ok := files[name]
		if !ok {
			continue
		}
		if err := tw.WriteHeader(&tar.Header{Name: top + "/" + name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return compressed.Bytes()
}

func goBinary(version string) string { return "tmt-go executable " + version }

// add publishes tag. With withAsset false the target's archive is absent.
// mutate may change the published checksum or recorded size.
func (f *goReleaseFixture) add(tag string, draft, prerelease, withAsset bool, mutate func(sum *string, size *int)) {
	version := strings.TrimPrefix(tag, "go-v")
	name := "tmt-go-" + f.target
	archive := goArchive(f.t, name, map[string]string{
		"LICENSE": "license", "tmt-go": goBinary(version), "TMT-GO-INSTALL.md": "install", "THIRD-PARTY-NOTICES.txt": "notices",
	})
	sum := fmt.Sprintf("%x *%s.tar.gz\n\n", sha256.Sum256(archive), name)
	size := len(archive)
	if mutate != nil {
		mutate(&sum, &size)
	}
	assets := []map[string]any{{"name": "tmt-go-install.sh", "size": 10}}
	if withAsset {
		assets = append(assets, map[string]any{"name": name + ".tar.gz", "size": size},
			map[string]any{"name": name + ".tar.gz.sha256", "size": len(sum)})
		f.assets[tag+"/"+name+".tar.gz"] = archive
		f.assets[tag+"/"+name+".tar.gz.sha256"] = []byte(sum)
	}
	f.releases = append(f.releases, map[string]any{"tag_name": tag, "draft": draft, "prerelease": prerelease, "assets": assets})
}

func (f *goReleaseFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.auth = append(f.auth, r.Host+" "+r.Header.Get("Authorization"))
	f.mu.Unlock()
	switch {
	case r.Host == "api.github.com" && r.URL.Path == "/repos/tmt-ninja/tmt/releases":
		if r.URL.Query().Get("page") != "1" {
			_, _ = w.Write([]byte("[]"))
			return
		}
		_ = json.NewEncoder(w).Encode(f.releases)
	case r.Host == "api.github.com" && strings.HasPrefix(r.URL.Path, "/repos/tmt-ninja/tmt/releases/tags/"):
		tag := strings.TrimPrefix(r.URL.Path, "/repos/tmt-ninja/tmt/releases/tags/")
		for _, candidate := range f.releases {
			if candidate["tag_name"] == tag && candidate["draft"] == false {
				_ = json.NewEncoder(w).Encode(candidate)
				return
			}
		}
		http.NotFound(w, r)
	case r.Host == "github.com" && strings.HasPrefix(r.URL.Path, "/tmt-ninja/tmt/releases/download/"):
		f.downloads.Add(1)
		body, ok := f.assets[strings.TrimPrefix(r.URL.Path, "/tmt-ninja/tmt/releases/download/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	default:
		f.t.Errorf("unexpected request %s %s", r.Host, r.URL)
		http.NotFound(w, r)
	}
}

type goLoopbackTransport struct {
	server *url.URL
	tls    http.RoundTripper
}

func (t goLoopbackTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	local := request.Clone(request.Context())
	local.URL.Scheme, local.URL.Host = t.server.Scheme, t.server.Host
	local.Host = request.URL.Host
	return t.tls.RoundTrip(local)
}

func (f *goReleaseFixture) source() *release.GoSource {
	server := httptest.NewUnstartedServer(f)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	f.t.Cleanup(server.Close)
	sink, err := url.Parse(server.URL)
	if err != nil {
		f.t.Fatal(err)
	}
	client := server.Client()
	client.Transport = goLoopbackTransport{server: sink, tls: client.Transport}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return release.NewGoSourceWithClient(client, func(key string) (string, bool) {
		value, ok := f.env[key]
		return value, ok
	})
}

// goInstalledPrefix lays out <prefix> as tmt-go-install.sh would for running.
func goInstalledPrefix(t *testing.T, running string) (prefix, link string) {
	t.Helper()
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(prefix, "lib", "tmt-go", running)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tmt-go"), []byte(goBinary(running)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	link = filepath.Join(prefix, "bin", "tmt-go")
	if err := os.Symlink("../lib/tmt-go/"+running+"/tmt-go", link); err != nil {
		t.Fatal(err)
	}
	return prefix, link
}

func goStandardReleases(f *goReleaseFixture) {
	f.add("go-v0.9.0-alpha.50", false, true, true, nil)
	f.add("go-v1.0.0-alpha.3", false, true, true, nil)
	f.add("go-v1.0.0-alpha.12", false, true, true, nil)
	f.add("go-v1.0.0-alpha.20", true, true, true, nil)  // draft
	f.add("go-v1.0.1-alpha.1", false, false, true, nil) // not a prerelease
	f.add("v9.0.0-alpha.1", false, true, true, nil)     // native tag
	f.add("go-v1.0.0-alpha.15", false, true, false, nil)
}

type goUpgradeRun struct {
	status         int
	stdout, stderr string
	report         map[string]any
}

func runGoUpgradeFixture(t *testing.T, f *goReleaseFixture, running, link string, args ...string) goUpgradeRun {
	t.Helper()
	previous := Version
	Version = running
	t.Cleanup(func() { Version = previous })
	goPrivateWorld(t)
	t.Setenv("TMT_GO_PREFIX", "")
	status, stdout, stderr := goUpgradeInvoke(t, f, link, args...)
	run := goUpgradeRun{status: status, stdout: stdout.String(), stderr: stderr.String()}
	if strings.Contains(strings.Join(args, " "), "--json") {
		if err := json.Unmarshal(stdout.Bytes(), &run.report); err != nil {
			t.Fatalf("upgrade %v: stdout %q is not JSON (stderr %q): %v", args, stdout.String(), stderr.String(), err)
		}
	}
	return run
}

// goPrivateWorld points every root and proxy away from the host: an
// upgrade must reach only the loopback release server and the private prefix.
func goPrivateWorld(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	for name, value := range map[string]string{
		"HOME": root, "TMT_GO_HOME": filepath.Join(root, "go"), "XDG_CONFIG_HOME": filepath.Join(root, "config"),
		"XDG_DATA_HOME": filepath.Join(root, "data"), "XDG_CACHE_HOME": filepath.Join(root, "cache"),
		"XDG_STATE_HOME": filepath.Join(root, "state"), "HTTPS_PROXY": "http://127.0.0.1:1", "HTTP_PROXY": "http://127.0.0.1:1",
	} {
		t.Setenv(name, value)
	}
}

// goUpgradeInvoke parses and runs upgrade in this process, without the
// caller-session observation app.run adds after a command.
func goUpgradeInvoke(t *testing.T, f *goReleaseFixture, executable string, args ...string) (int, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	invocation, failure := parse(append([]string{"upgrade"}, args...))
	if failure != nil {
		t.Fatalf("parse %v: %+v", args, failure)
	}
	app := application{hookFlusherExecutable: executable, goUpgradeSource: f.source()}
	return app.runUpgrade(t.Context(), invocation, &stdout, &stderr), &stdout, &stderr
}

func goLinkTarget(t *testing.T, link string) string {
	t.Helper()
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func TestGoUpgradeInstallsTheNewestPublishedPrereleaseAsTheInstallerDoes(t *testing.T) {
	f := newGoReleaseFixture(t)
	goStandardReleases(f)
	prefix, link := goInstalledPrefix(t, "1.0.0-alpha.3")
	run := runGoUpgradeFixture(t, f, "1.0.0-alpha.3", link, "--json")
	if run.status != 0 || run.report["status"] != "installed" || run.report["version"] != "1.0.0-alpha.12" ||
		run.report["tag"] != "go-v1.0.0-alpha.12" || run.report["previous"] != "1.0.0-alpha.3" || run.report["changed"] != true {
		t.Fatalf("upgrade = %+v", run)
	}
	if got := goLinkTarget(t, link); got != "../lib/tmt-go/1.0.0-alpha.12/tmt-go" {
		t.Fatalf("link -> %q", got)
	}
	dir := filepath.Join(prefix, "lib", "tmt-go", "1.0.0-alpha.12")
	for name, mode := range map[string]os.FileMode{"tmt-go": 0o755, "LICENSE": 0o644, "TMT-GO-INSTALL.md": 0o644, "THIRD-PARTY-NOTICES.txt": 0o644} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != mode {
			t.Fatalf("%s: %v %v", name, info, err)
		}
	}
	if body, err := os.ReadFile(link); err != nil || string(body) != goBinary("1.0.0-alpha.12") {
		t.Fatalf("installed executable %q %v", body, err)
	}
	// The previous version stays for rollback; nothing else appears.
	entries, err := os.ReadDir(filepath.Join(prefix, "lib", "tmt-go"))
	if err != nil || len(entries) != 2 || entries[0].Name() != "1.0.0-alpha.12" || entries[1].Name() != "1.0.0-alpha.3" {
		t.Fatalf("lib/tmt-go = %v %v", entries, err)
	}
	if bin, err := os.ReadDir(filepath.Join(prefix, "bin")); err != nil || len(bin) != 1 {
		t.Fatalf("bin = %v %v", bin, err)
	}
	human := runGoUpgradeFixture(t, f, "1.0.0-alpha.12", link)
	if human.status != 0 || human.stdout != "tmt-go 1.0.0-alpha.12 is current at "+link+".\n" || human.stderr != "" {
		t.Fatalf("rerun = %+v", human)
	}
}

func TestGoUpgradeNeverDowngradesWithoutTo(t *testing.T) {
	for _, running := range []string{"1.0.0-alpha.12", "1.0.0-alpha.40", "1.1.0-alpha.1"} {
		t.Run(running, func(t *testing.T) {
			f := newGoReleaseFixture(t)
			goStandardReleases(f)
			_, link := goInstalledPrefix(t, running)
			run := runGoUpgradeFixture(t, f, running, link, "--json")
			if run.status != 0 || run.report["status"] != "current" || run.report["version"] != running || run.report["changed"] != false {
				t.Fatalf("upgrade = %+v", run)
			}
			if f.downloads.Load() != 0 || goLinkTarget(t, link) != "../lib/tmt-go/"+running+"/tmt-go" {
				t.Fatalf("downloads %d, link %q", f.downloads.Load(), goLinkTarget(t, link))
			}
		})
	}
}

func TestGoUpgradeToInstallsThatExactPrerelease(t *testing.T) {
	f := newGoReleaseFixture(t)
	goStandardReleases(f)
	prefix, link := goInstalledPrefix(t, "1.0.0-alpha.12")
	// Down, with a plain warning.
	down := runGoUpgradeFixture(t, f, "1.0.0-alpha.12", link, "--to", "go-v0.9.0-alpha.50", "--json")
	if down.status != 0 || down.report["status"] != "installed" || down.report["version"] != "0.9.0-alpha.50" || down.report["downgrade"] != true ||
		down.stderr != "Warning: installing tmt-go 0.9.0-alpha.50, older than the running 1.0.0-alpha.12. Its data root is not downgraded.\n" {
		t.Fatalf("--to older = %+v", down)
	}
	if got := goLinkTarget(t, link); got != "../lib/tmt-go/0.9.0-alpha.50/tmt-go" {
		t.Fatalf("link -> %q", got)
	}
	// The same version by bare version: downloaded, verified, current.
	before := f.downloads.Load()
	same := runGoUpgradeFixture(t, f, "0.9.0-alpha.50", link, "--to", "0.9.0-alpha.50", "--json")
	if same.status != 0 || same.report["status"] != "current" || same.report["changed"] != false || f.downloads.Load() != before+2 {
		t.Fatalf("--to same = %+v (downloads %d)", same, f.downloads.Load()-before)
	}
	// Back up to the kept directory: the link moves, the directory is reused.
	up := runGoUpgradeFixture(t, f, "0.9.0-alpha.50", link, "--to", "go-v1.0.0-alpha.12", "--json")
	if up.status != 0 || up.report["status"] != "installed" || up.report["changed"] != false || up.report["downgrade"] != false ||
		goLinkTarget(t, link) != "../lib/tmt-go/1.0.0-alpha.12/tmt-go" {
		t.Fatalf("--to kept = %+v", up)
	}
	if _, err := os.Stat(filepath.Join(prefix, "lib", "tmt-go", "0.9.0-alpha.50", "tmt-go")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ to, message string }{
		{"go-v1.0.0-alpha.20", "No published tmt-go prerelease go-v1.0.0-alpha.20. Nothing was changed."},
		{"go-v1.0.1-alpha.1", "No published tmt-go prerelease go-v1.0.1-alpha.1. Nothing was changed."},
		{"go-v1.0.0-alpha.99", "No published tmt-go prerelease go-v1.0.0-alpha.99. Nothing was changed."},
		{"go-v1.0.0-alpha.15", "tmt-go 1.0.0-alpha.15 has no archive for " + f.target + ". Nothing was changed."},
		{"v9.0.0-alpha.1", `"v9.0.0-alpha.1" is not a tmt-go prerelease; select a go-v<version>-alpha.<n> tag or its version. Nothing was changed.`},
	} {
		run := runGoUpgradeFixture(t, f, "1.0.0-alpha.12", link, "--to", tc.to, "--json")
		failure, _ := run.report["error"].(map[string]any)
		if run.status != 1 || failure["code"] != "GO_UPGRADE_FAILED" || failure["message"] != tc.message {
			t.Errorf("--to %s = %+v", tc.to, run)
		}
		if goLinkTarget(t, link) != "../lib/tmt-go/1.0.0-alpha.12/tmt-go" {
			t.Fatalf("--to %s moved the link", tc.to)
		}
	}
}

func TestGoUpgradeVerifiesTheArchiveBeforeWritingAnything(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mutate  func(sum *string, size *int)
		message string
	}{
		{"checksum mismatch", func(sum *string, _ *int) {
			*sum = strings.Repeat("0", 64) + (*sum)[64:]
		}, "The downloaded tmt-go archive has the wrong SHA-256. Nothing was changed."},
		{"checksum for another asset", func(sum *string, _ *int) {
			*sum = (*sum)[:64] + " *tmt-go-other.tar.gz\n"
		}, "The published tmt-go checksum is not valid. Nothing was changed."},
		{"recorded size larger", func(_ *string, size *int) { *size++ },
			"The downloaded tmt-go archive has the wrong size. Nothing was changed."},
		{"recorded size smaller", func(_ *string, size *int) { *size-- },
			"Could not download the tmt-go archive, or it exceeds its published size. Nothing was changed."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGoReleaseFixture(t)
			f.add("go-v1.0.0-alpha.3", false, true, true, nil)
			f.add("go-v1.0.0-alpha.12", false, true, true, tc.mutate)
			prefix, link := goInstalledPrefix(t, "1.0.0-alpha.3")
			run := runGoUpgradeFixture(t, f, "1.0.0-alpha.3", link, "--json")
			failure, _ := run.report["error"].(map[string]any)
			if run.status != 1 || failure["code"] != "GO_UPGRADE_FAILED" || failure["message"] != tc.message {
				t.Fatalf("upgrade = %+v", run)
			}
			goAssertUnchanged(t, prefix, link, "1.0.0-alpha.3")
		})
	}
}

func goAssertUnchanged(t *testing.T, prefix, link, running string) {
	t.Helper()
	if got := goLinkTarget(t, link); got != "../lib/tmt-go/"+running+"/tmt-go" {
		t.Fatalf("link -> %q", got)
	}
	entries, err := os.ReadDir(filepath.Join(prefix, "lib", "tmt-go"))
	if err != nil || len(entries) != 1 || entries[0].Name() != running {
		t.Fatalf("lib/tmt-go = %v %v", entries, err)
	}
	if bin, err := os.ReadDir(filepath.Join(prefix, "bin")); err != nil || len(bin) != 1 {
		t.Fatalf("bin = %v %v", bin, err)
	}
}

func TestGoUpgradeFailureLeavesTheEarlierLink(t *testing.T) {
	f := newGoReleaseFixture(t)
	goStandardReleases(f)
	prefix, link := goInstalledPrefix(t, "1.0.0-alpha.3")
	// A version directory with other contents is never replaced.
	other := filepath.Join(prefix, "lib", "tmt-go", "1.0.0-alpha.12")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "tmt-go"), []byte("something else"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := runGoUpgradeFixture(t, f, "1.0.0-alpha.3", link, "--json")
	failure, _ := run.report["error"].(map[string]any)
	if run.status != 1 || failure["message"] != other+" exists with other contents. Nothing was changed." {
		t.Fatalf("upgrade = %+v", run)
	}
	if got := goLinkTarget(t, link); got != "../lib/tmt-go/1.0.0-alpha.3/tmt-go" {
		t.Fatalf("link -> %q", got)
	}
	if body, err := os.ReadFile(filepath.Join(other, "tmt-go")); err != nil || string(body) != "something else" {
		t.Fatalf("other version dir changed: %q %v", body, err)
	}
}

func TestGoUpgradeRefusesWhatItCannotFollow(t *testing.T) {
	f := newGoReleaseFixture(t)
	goStandardReleases(f)
	prefix, link := goInstalledPrefix(t, "1.0.0-alpha.3")
	for _, args := range [][]string{{"--channel", "alpha"}, {"--unpin"}, {"--allow-schema-ahead"}} {
		run := runGoUpgradeFixture(t, f, "1.0.0-alpha.3", link, append(args, "--json")...)
		failure, _ := run.report["error"].(map[string]any)
		want := "tmt-go upgrade follows only the tmt-go prerelease channel; " + args[0] + " does not apply. Use tmt-go upgrade, or --to <go-v tag or version>. Nothing was changed."
		if run.status != 1 || failure["code"] != "GO_UPGRADE_UNSUPPORTED_OPTION" || failure["message"] != want || run.stderr != "" {
			t.Errorf("%v = %+v", args, run)
		}
	}
	// An executable outside the installer layout is not updated.
	unmanaged := filepath.Join(t.TempDir(), "tmt-go")
	if err := os.WriteFile(unmanaged, []byte("dev build"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := runGoUpgradeFixture(t, f, "1.0.0-alpha.3", unmanaged, "--json")
	failure, _ := run.report["error"].(map[string]any)
	if run.status != 1 || !strings.HasPrefix(fmt.Sprint(failure["message"]), "This tmt-go was not installed by tmt-go-install.sh") {
		t.Errorf("unmanaged = %+v", run)
	}
	// TMT_GO_PREFIX naming another prefix is refused, not followed.
	previous := Version
	Version = "1.0.0-alpha.3"
	defer func() { Version = previous }()
	goPrivateWorld(t)
	t.Setenv("TMT_GO_PREFIX", t.TempDir())
	if status, stdout, stderr := goUpgradeInvoke(t, f, link); status != 1 ||
		!strings.Contains(stderr.String(), "but this tmt-go is installed under "+prefix) {
		t.Errorf("TMT_GO_PREFIX elsewhere: %d %q %q", status, stdout.String(), stderr.String())
	}
	if f.downloads.Load() != 0 {
		t.Fatalf("refusals downloaded %d assets", f.downloads.Load())
	}
	goAssertUnchanged(t, prefix, link, "1.0.0-alpha.3")
}

func TestGoUpgradeSendsAGitHubTokenOnlyToTheAPI(t *testing.T) {
	f := newGoReleaseFixture(t)
	goStandardReleases(f)
	f.env = map[string]string{"GITHUB_TOKEN": "fixture-token"}
	_, link := goInstalledPrefix(t, "1.0.0-alpha.3")
	if run := runGoUpgradeFixture(t, f, "1.0.0-alpha.3", link, "--json"); run.status != 0 || run.report["status"] != "installed" {
		t.Fatalf("upgrade = %+v", run)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	want := []string{"api.github.com Bearer fixture-token", "github.com ", "github.com "}
	if strings.Join(f.auth, "|") != strings.Join(want, "|") {
		t.Fatalf("requests = %q, want %q", f.auth, want)
	}
}
