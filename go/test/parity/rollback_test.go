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

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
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
		args := []string{"talk", "Receiver", text, "--identity", "Sender", "--timeout", "20ms"}
		// Exercise the optional Digest tables before handing the database to the released CLI.
		if binary == goTmt && text == "still waiting" {
			args = append(args, "--priority", "normal")
		}
		timed := run(binary, 4, args...)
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
	if !slices.Contains(before["digest_priorities"], "request_id="+waiting) {
		t.Fatal("missing priority evidence before rollback")
	}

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

func TestRollbackAfterManagedCodexCapture(t *testing.T) {
	if !flavor.NativeCompatible {
		t.Skip("requires shipped nativecompat database")
	}
	root := t.TempDir()
	database := filepath.Join(root, "tmt.db")
	store, err := storage.Open(t.Context(), home.Root{Dir: root, Database: database})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	agent := core.Identity{ID: "f54672ae-5a6f-4d3b-92a6-bfef8480d66c", Name: "Member", CanonicalName: "member", Lifetime: core.LifetimeSaved}
	reservation := core.BindingReservation{
		Target: core.Binding{ID: "6c57fcc9-96b1-4022-b071-870b81288814", IdentityID: agent.ID, PaneID: "%1", PanePID: 789, PaneIncarnation: new("fixture-pane"),
			Server: core.ServerEvidence{Host: "tmux", ID: "fixture", Socket: filepath.Join(root, "unused.sock"), PID: 456, StartTime: "fixture-server"}},
		Publisher: core.ProcessIncarnation{PID: 123, StartIdentity: "fixture-publisher"}, CreatedAtMs: 2000, ExpiresAtMs: 3000}
	start := ports.CodexHookObservation{
		Owner:   core.ProcessIncarnation{PID: 601, StartIdentity: "fixture-owner"},
		Runtime: core.ProcessIncarnation{PID: 602, StartIdentity: "fixture-provider"},
		Session: "dbe69285-6405-4f2b-a643-755b742f5a8e", Kind: core.CodexHookStarted,
		Mode: core.ResumeRuntimeEmbedded, ObservedAtMs: 2600,
	}
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(agent, 1000); err != nil {
			return err
		}
		repo := tx.Bindings()
		if ok, err := repo.Reserve(reservation, nil); err != nil || !ok {
			return fmt.Errorf("reserve: %v", err)
		}
		b, err := repo.Activate(reservation, nil, 2100)
		if err != nil || b == nil {
			return fmt.Errorf("activate: %v", err)
		}
		intent := ports.LaunchIntent{Expected: *b, Driver: core.DriverCodex, Owner: start.Owner, CreatedAtMs: 2500, ExpiresAtMs: 3000}
		if ok, err := repo.CreateLaunchIntent(intent); err != nil || !ok {
			return fmt.Errorf("launch: %v", err)
		}
		start.Expected = *b
		if ok, err := repo.ObserveCodexHook(start); err != nil || !ok {
			return fmt.Errorf("start: %v", err)
		}
		admitted, err := repo.AdmitLaunch(ports.LaunchAdmission{Intent: intent, Runtime: start.Runtime, ObservedAtMs: 2800})
		if err != nil || admitted == nil {
			return fmt.Errorf("admit: %v", err)
		}
		start.Expected, start.Kind, start.Turn, start.ObservedAtMs = *admitted, core.CodexHookTurnStarted, "fixture-turn", 2900
		if ok, err := repo.ObserveCodexHook(start); err != nil || !ok {
			return fmt.Errorf("prompt: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	event, err := store.PrepareHookCapture(t.Context(), ports.HookCapturePreparation{
		Expected: start.Expected, Owner: start.Owner, Runtime: start.Runtime,
		Driver: core.DriverCodex, ProviderSession: start.Session, Turn: &start.Turn,
		ObservedAtMs: 3000, Final: &core.HookFinalText{Text: "saved", OriginalBytes: 5},
	})
	if err != nil || event == nil || event.Capture == nil || event.Capture.Batch == nil || !core.ValidUUID(*event.Capture.Batch) || (*event.Capture.Batch)[14] != '5' {
		t.Fatalf("prepared Codex capture: %+v %v", event, err)
	}
	if receipt, err := store.CommitCapture(t.Context(), *event); err != nil || receipt.Outcome != core.HookCaptureCommitted {
		t.Fatalf("capture: %+v %v", receipt, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	checkCapture := func() {
		t.Helper()
		db, err := sql.Open("sqlite", "file:"+database+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var body string
		if err := db.QueryRowContext(t.Context(), `SELECT r.text FROM recent_responses r
			JOIN capture_entries e ON e.response_sequence=r.sequence AND e.kind='final'
			JOIN capture_batches b ON b.id=e.batch_id
			JOIN hook_capture_receipts h ON h.batch_id=b.id
			WHERE b.id=? AND b.driver='codex' AND h.event_id=?`, *event.Capture.Batch, event.ID).Scan(&body); err != nil || body != "saved" {
			t.Fatalf("stored Codex final = %q, %v", body, err)
		}
	}
	checkCapture()
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only: downloads the pinned Rust release")
	}
	runNative(t, fetchRollbackRelease(t, filepath.Join(t.TempDir(), "rust")), root, "identity", "show", "Member", "--json")
	checkCapture()
}

func TestRollbackFlushesPendingAgyFinalAsEmpty(t *testing.T) {
	if !flavor.NativeCompatible || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted nativecompat rollback downloads the pinned Rust release")
	}
	ctx := t.Context()
	dir := t.TempDir()
	root := home.Root{Dir: dir, Database: filepath.Join(dir, "tmt.db")}
	store, err := storage.Open(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := uint64(time.Now().UnixMilli())
	agent := core.Identity{ID: "f54672ae-5a6f-4d3b-92a6-bfef8480d66c", Name: "Member", CanonicalName: "member", Lifetime: core.LifetimeSaved}
	sender := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Sender", CanonicalName: "sender", Lifetime: core.LifetimeSaved}
	reservation := core.BindingReservation{
		Target: core.Binding{ID: "6c57fcc9-96b1-4022-b071-870b81288814", IdentityID: agent.ID, PaneID: "%1", PanePID: 789, PaneIncarnation: new("fixture-pane"),
			Server: core.ServerEvidence{Host: "tmux", ID: "fixture", Socket: filepath.Join(dir, "unused.sock"), PID: 456, StartTime: "fixture-server"}},
		Publisher: core.ProcessIncarnation{PID: 123, StartIdentity: "fixture-publisher"}, CreatedAtMs: now, ExpiresAtMs: now + 1000}
	key := reservation.Target.EndpointKey()
	provider := core.ProcessIncarnation{PID: 602, StartIdentity: "fixture-provider"}
	const session = "fixture-session"
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		for _, who := range []core.Identity{agent, sender} {
			if err := tx.Identities().Insert(who, now); err != nil {
				return err
			}
		}
		repo := tx.Bindings()
		if ok, err := repo.Reserve(reservation, nil); err != nil || !ok {
			return fmt.Errorf("reserve: %v", err)
		}
		if b, err := repo.Activate(reservation, nil, now+1); err != nil || b == nil {
			return fmt.Errorf("activate: %v", err)
		}
		target, err := repo.ReadAgyHookTarget(key)
		if err != nil || target == nil {
			return fmt.Errorf("target: %v", err)
		}
		if ok, err := repo.ObserveAgyStartup(ports.AgyStartupObservation{Target: *target, Runtime: provider, Session: session, ObservedAtMs: now + 2}); err != nil || !ok {
			return fmt.Errorf("startup: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	request := core.PrepareRequest{RequestID: "req_22222222-2222-4222-8222-222222222222", AttemptID: "44444444-4444-4444-8444-444444444444",
		Kind: core.RequestKindRequest, Origin: core.RequestOriginPerson, Originator: core.Originator{Kind: core.OriginatorExplicit, IdentityID: &sender.ID},
		Route: core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &agent.ID}, Recipient: &agent.ID, Message: "rollback prompt", ExpiresAtMs: now + 60000, RetentionDays: 1, Wait: true}
	if _, err := storage.NewRequestService(store, fixtureClock(now+3)).Enqueue(ctx, request); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.StartDigestReplyCapture(ctx, request.RequestID, request.Message, now+4); err != nil || !ok {
		t.Fatalf("delivery: %v %v", ok, err)
	}
	var target *ports.AgyHookTarget
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		repo := tx.Bindings()
		var err error
		target, err = repo.ReadAgyHookTarget(key)
		if err != nil || target == nil {
			return fmt.Errorf("prompt target: %v", err)
		}
		if ok, err := repo.ObserveAgyPreInvocation(ports.AgyPreInvocationObservation{Target: *target, Runtime: provider, Session: session, Invocation: 1, Prompt: &request.Message, ObservedAtMs: now + 5}); err != nil || !ok {
			return fmt.Errorf("prompt: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	event, err := store.PrepareHookCapture(ctx, ports.HookCapturePreparation{Expected: target.Binding, CaptureSelectionFingerprint: target.CaptureSelectionFingerprint,
		Driver: core.DriverAgy, Runtime: provider, ProviderSession: session, ObservedAtMs: now + 6, FollowUp: core.HookCaptureFollowUp{Usage: true}})
	if err != nil || event == nil || event.Capture == nil || event.Capture.Batch == nil || event.Capture.Admitted != core.HookCaptureCommitted || event.ID[14] != '4' {
		t.Fatalf("prepare: %+v %v", event, err)
	}
	// The exact step-40 wire vector pinned by TestAgyPendingFinalID.
	event.ID = "a6790100-028c-86a4-8fed-cba987654321"
	queue, err := storage.OpenHookQueue(ctx, root, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer queue.Close()
	if pub, err := queue.Enqueue(ctx, *event); err != nil || pub.Status != core.HookPublicationQueued {
		t.Fatalf("publish: %+v %v", pub, err)
	}
	if err := queue.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+root.Database+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var state string
	if err := db.QueryRowContext(ctx, "SELECT state FROM request_passthrough WHERE request_id=?", request.RequestID).Scan(&state); err != nil || state != "bound" {
		t.Fatalf("before rollback: %q %v", state, err)
	}
	runNative(t, fetchRollbackRelease(t, filepath.Join(t.TempDir(), "rust")), dir, "__flush", string(event.ID))
	var outcome string
	var answers int
	if err := db.QueryRowContext(ctx, `SELECT p.state,h.outcome,(SELECT COUNT(*) FROM request_responses WHERE request_id=p.request_id)
		FROM request_passthrough p JOIN hook_capture_receipts h ON h.identity_id=? AND h.event_id=? AND h.batch_id=?
		WHERE p.request_id=?`, agent.ID, event.ID, *event.Capture.Batch, request.RequestID).Scan(&state, &outcome, &answers); err != nil || state != "no_answer" || outcome != "committed" || answers != 0 {
		t.Fatalf("native empty Stop: %q %q answers=%d %v", state, outcome, answers, err)
	}
	q, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "hook-writes.db")+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	var remaining, invalid int
	if err := q.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM hook_writes),(SELECT COUNT(*) FROM invalid_hook_writes)").Scan(&remaining, &invalid); err != nil || remaining != 0 || invalid != 0 {
		t.Fatalf("remaining=%d quarantined=%d %v", remaining, invalid, err)
	}
}
