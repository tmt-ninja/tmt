package parity

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// nativeReleasePins reads native-release.pins: the published Rust CLI a
// rollback returns to (tmt-lead condition 3, #6938) and, per target, its
// archive and the sha256 its dist-manifest.json lists.
func nativeReleasePins(t *testing.T) (release string, archives map[string][2]string) {
	t.Helper()
	pins := readNativeReleasePins(t)
	archives = map[string][2]string{}
	for _, pin := range pins {
		if pin.product != "tmt" {
			continue
		}
		if release != "" && pin.release != release {
			t.Fatalf("native-release.pins names tmt releases %s and %s", release, pin.release)
		}
		release = pin.release
		archives[pin.target] = [2]string{pin.archive, pin.sha256}
	}
	if release == "" || len(archives) == 0 {
		t.Fatal("native-release.pins names no tmt release or archive")
	}
	return release, archives
}

type nativeReleasePin struct{ product, release, target, archive, sha256 string }

func readNativeReleasePins(t *testing.T) []nativeReleasePin {
	t.Helper()
	body, err := os.ReadFile("native-release.pins")
	if err != nil {
		t.Fatal(err)
	}
	var pins []nativeReleasePin
	for _, line := range strings.Split(string(body), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 5 || strings.Join(fields, " ") != line {
			t.Fatalf("malformed pin line %q", line)
		}
		pins = append(pins, nativeReleasePin{fields[0], fields[1], fields[2], fields[3], fields[4]})
	}
	return pins
}

// A store the shipped Go tmt wrote stays readable by the Rust release it
// replaces, with every row kept; a v2_ receipt either one issued is accepted
// by the other.
func TestRollbackToTheRustReleaseKeepsTheGoStoreAndReceipts(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("rollback concerns the shipped nativecompat tmt")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only: downloads the pinned Rust release")
	}
	world := t.TempDir()
	goTmt := filepath.Join(world, "go", "tmt")
	buildGoBinary(t, goTmt)
	rustTmt := fetchRollbackRelease(t, filepath.Join(world, "rust"))
	state := filepath.Join(world, "state")
	env := append(tmuxtest.GuardEnv(),
		"PATH=/usr/bin:/bin",
		"HOME="+world,
		"TMT_HOME="+state,
		"XDG_CONFIG_HOME="+filepath.Join(world, ".config"),
	)
	run := func(binary string, want int, args ...string) map[string]any {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, append(args, "--json")...)
		cmd.Dir = world
		cmd.Env = env
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := clitest.Output(cmd)
		status := 0
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			status = exit.ExitCode()
		} else if err != nil {
			t.Fatalf("%s %v: %v", filepath.Base(filepath.Dir(binary)), args, err)
		}
		var document map[string]any
		if status != want || json.Unmarshal(out, &document) != nil {
			t.Fatalf("%s %v: status %d (want %d)\nstdout %s\nstderr %s", filepath.Base(filepath.Dir(binary)), args, status, want, out, &stderr)
		}
		return document
	}
	field := func(document map[string]any, path ...string) string {
		var value any = document
		for _, key := range path {
			object, _ := value.(map[string]any)
			value = object[key]
		}
		text, _ := value.(string)
		return text
	}
	// One request through the inbox: the sender times out at once, the
	// receiver's exchange carries the receipt.
	var receiver string
	request := func(binary, text string) (requestID, receipt string) {
		t.Helper()
		timed := run(binary, 4, "talk", "Receiver", text, "--identity", "Sender", "--timeout", "20ms")
		requestID = field(timed, "requestId")
		detail := run(binary, 0, "x", "show", requestID, "--incoming", "--identity", receiver)
		receipt = field(detail, "exchange", "reply", "receipt")
		if requestID == "" || !strings.HasPrefix(receipt, "v2_") {
			t.Fatalf("%s request %q receipt %q", filepath.Base(filepath.Dir(binary)), requestID, receipt)
		}
		return requestID, receipt
	}

	// The Go tmt writes the store: identities, a completed exchange with its
	// retained result, and one left waiting in the inbox.
	run(goTmt, 0, "identity", "create", "Sender")
	receiver = field(run(goTmt, 0, "identity", "create", "Receiver"), "identity", "id")
	answered, receipt := request(goTmt, "answered by Go")
	run(goTmt, 0, "reply", answered, "--receipt", receipt, "--message", "Go reply")
	waiting, _ := request(goTmt, "still waiting")
	before := storeRows(t, filepath.Join(state, "tmt.db"))

	// The Rust release opens it, reads every kind of record, and loses none.
	if got := field(run(rustTmt, 0, "result", answered), "response"); got != "Go reply" {
		t.Fatalf("Rust reads the Go result as %q", got)
	}
	inbox := run(rustTmt, 0, "inbox", "--identity", receiver)
	if items, _ := inbox["items"].([]any); len(items) != 1 || field(items[0].(map[string]any), "requestId") != waiting {
		t.Fatalf("Rust inbox = %v", inbox)
	}
	run(rustTmt, 0, "identity", "show", "Receiver")
	run(rustTmt, 0, "ls")
	after := storeRows(t, filepath.Join(state, "tmt.db"))
	for table, keys := range before {
		for _, key := range keys {
			if !slices.Contains(after[table], key) {
				t.Errorf("the Rust release lost %s row %s", table, key)
			}
		}
	}

	// A receipt the Rust release issued is accepted by the Go tmt, and the
	// Rust release reads the reply Go stored for it.
	rustRequest, rustReceipt := request(rustTmt, "answered after rollback")
	run(goTmt, 0, "reply", rustRequest, "--receipt", rustReceipt, "--message", "Go reply to Rust")
	if got := field(run(goTmt, 0, "result", rustRequest), "response"); got != "Go reply to Rust" {
		t.Fatalf("Go result of the Rust request = %q", got)
	}
	if got := field(run(rustTmt, 0, "result", rustRequest), "response"); got != "Go reply to Rust" {
		t.Fatalf("Rust result of its own request after a Go reply = %q", got)
	}
}

// storeRows lists each table's rows by their first column, read-only.
func storeRows(t *testing.T, database string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+database+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tables, err := db.QueryContext(t.Context(), `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var name string
		if err := tables.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := errors.Join(tables.Err(), tables.Close()); err != nil {
		t.Fatal(err)
	}
	rows := map[string][]string{}
	for _, name := range names {
		result, err := db.QueryContext(t.Context(), `SELECT * FROM "`+strings.ReplaceAll(name, `"`, `""`)+`"`)
		if err != nil {
			t.Fatal(err)
		}
		columns, err := result.Columns()
		if err != nil {
			t.Fatal(err)
		}
		for result.Next() {
			values := make([]any, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			if err := result.Scan(pointers...); err != nil {
				t.Fatal(err)
			}
			rows[name] = append(rows[name], fmt.Sprintf("%s=%v", columns[0], values[0]))
		}
		if err := errors.Join(result.Err(), result.Close()); err != nil {
			t.Fatal(err)
		}
	}
	if len(rows["identities"]) < 2 {
		t.Fatalf("the Go store holds no identities: %v", rows)
	}
	return rows
}

// fetchRollbackRelease downloads this target's pinned archive, checks its
// digest and returns its tmt.
func fetchRollbackRelease(t *testing.T, dir string) string {
	t.Helper()
	release, archives := nativeReleasePins(t)
	pinned, ok := archives[runtime.GOOS+"/"+runtime.GOARCH]
	if !ok {
		t.Skipf("no %s archive for %s/%s", release, runtime.GOOS, runtime.GOARCH)
	}
	name, digest := pinned[0], pinned[1]
	url := "https://github.com/tmt-ninja/tmt/releases/download/" + release + "/" + name
	var body []byte
	var err error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 5 * time.Second)
		}
		if body, err = download(t.Context(), url); err == nil {
			break
		}
	}
	if err != nil {
		t.Fatalf("download %s: %v", url, err)
	}
	if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != digest {
		t.Fatalf("%s does not match its pinned digest", name)
	}
	compressed, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	archive := tar.NewReader(compressed)
	want := strings.TrimSuffix(name, ".tar.gz") + "/tmt"
	for {
		header, err := archive.Next()
		if err != nil {
			t.Fatalf("%s has no %s: %v", name, want, err)
		}
		if header.Name != want || header.Typeflag != tar.TypeReg {
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "tmt")
		executable, err := io.ReadAll(io.LimitReader(archive, 256<<20))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, executable, 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
}

func download(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, 128<<20))
}

// native-release.pins is the one owner of the pinned Rust release: the
// rollback row and go/scripts/native-release-oracle.sh both read it, so it
// names one release and a sha256 for each native target.
func TestNativeReleasePinsNameEveryNativeTarget(t *testing.T) {
	release, archives := nativeReleasePins(t)
	if !strings.HasPrefix(release, "v") {
		t.Fatalf("release %q", release)
	}
	for _, key := range []string{"darwin/arm64", "linux/arm64", "linux/amd64"} {
		if _, ok := archives[key]; !ok {
			t.Errorf("no tmt pin for %s", key)
		}
	}
	if len(archives) != 3 {
		t.Errorf("pins name %d tmt targets", len(archives))
	}
	// The Colab parity legs run the extensions on Linux runners only.
	seen := map[string]bool{}
	for _, pin := range readNativeReleasePins(t) {
		prefix := map[string]string{"tmt": "tmt-cli-", "tmt-colab": "tmt-colab-", "tmt-remote": "tmt-remote-"}[pin.product]
		if _, err := hex.DecodeString(pin.sha256); prefix == "" || err != nil || len(pin.sha256) != 64 ||
			!strings.HasPrefix(pin.archive, prefix) || !strings.HasSuffix(pin.archive, ".tar.gz") ||
			pin.product != "tmt" && !strings.HasPrefix(pin.release, pin.product+"-v") || seen[pin.product+" "+pin.target] {
			t.Errorf("pin %+v", pin)
		}
		seen[pin.product+" "+pin.target] = true
	}
	for _, key := range []string{"tmt-colab linux/arm64", "tmt-colab linux/amd64", "tmt-remote linux/arm64", "tmt-remote linux/amd64"} {
		if !seen[key] {
			t.Errorf("no pin for %s", key)
		}
	}
}
