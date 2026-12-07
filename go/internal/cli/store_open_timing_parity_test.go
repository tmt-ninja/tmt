package cli

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// TestStoreOpenTimingPairLogsBothArms measures and asserts no time. It logs
// where a fresh process spends its wall time on both arms, to locate the cost
// the performance-baseline row shows on the first open of a fresh database
// (#6938): one line per sample, prefix STORE_OPEN_TIMING.
//
// It runs only where the native arm is configured (the hosted native-pairs
// job). That job runs without -v, so the lines are also written to the test
// binary's own standard output and, when the job names one, to its step
// summary file; t.Log alone would be shown only for a failing test.
//
// The Go arm's split uses exported storage calls and plain SQL on the same
// engine: it does not time the inside of storage.Open. The migration chain is
// therefore the difference between a fresh and a current open, not a direct
// reading, and the two single statements are the store's own, run alone.
func TestStoreOpenTimingPairLogsBothArms(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if !flavor.NativeCompatible || flavor.Trial || native == "" {
		t.Skip("logs timings only beside the native arm, in the merged build")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt-go")
	if build.err != nil {
		t.Fatal(build.err)
	}
	log := newStoreTimingLog(t)
	// The oracle of this job is a dev-profile build (its own crates are not
	// optimised); a release-profile native joins as a third arm when the job
	// provides one.
	arms := []storeTimingArm{{"native-dev", native, "TMT_HOME"}, {"go", build.path, flavor.EnvHome}}
	if released := os.Getenv("TMT_GO_PARITY_NATIVE_RELEASE"); released != "" {
		arms = append(arms, storeTimingArm{"native-release", released, "TMT_HOME"})
	}
	const freshSamples, warmSamples = 7, 15

	// created[i] is a home whose database arm i created first.
	created := make([]string, len(arms))
	for index, arm := range arms {
		for sample := range freshSamples {
			// A process that opens no store: the cost of starting at all.
			world := t.TempDir()
			log.sample(arm.name, "start-no-store", sample, arm.run(t, world, true, "--help"))
		}
		for sample := range freshSamples {
			// The first store-opening command on a brand-new private home.
			world := t.TempDir()
			log.sample(arm.name, "fresh-first-open", sample, arm.run(t, world, true, "identity", "create", "Fresh", "--json"))
			if sample == 0 {
				created[index] = world
				// The second open of the database this arm just created.
				log.sample(arm.name, "warm-second-open", 0, arm.run(t, world, true, "identity", "show", "Fresh", "--json"))
			}
		}
		for sample := range warmSamples {
			// A fresh process each time on an existing, current database.
			log.sample(arm.name, "warm-open", sample, arm.run(t, created[index], true, "identity", "show", "Fresh", "--json"))
		}
	}
	// Each arm's first open of a database the other arm created. A refusal is
	// a result here, not a failure: it is logged with its exit status.
	for _, arm := range arms {
		for _, other := range arms {
			if (arm.name == "go") == (other.name == "go") {
				continue // Go against each native arm, both ways.
			}
			world := t.TempDir()
			other.run(t, world, true, "identity", "create", "Fresh", "--json")
			result := arm.run(t, world, false, "identity", "create", "Second", "--json")
			log.sample(arm.name, "first-open-of-"+other.name+"-created", 0, result)
		}
	}
	logGoStoreSplit(t, log, freshSamples, warmSamples)
}

type storeTimingArm struct{ name, executable, rootEnv string }

type storeTimingResult struct {
	wall   time.Duration
	status int
	note   string
}

// run starts one fresh process on the private world and times it from start
// to exit. Every path the command can touch is inside world.
func (a storeTimingArm) run(t *testing.T, world string, mustSucceed bool, args ...string) storeTimingResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.executable, args...)
	cmd.Env = append(tmuxtest.GuardEnv(), "HOME="+filepath.Join(world, "home"),
		"XDG_CONFIG_HOME="+filepath.Join(world, "xdg"), a.rootEnv+"="+filepath.Join(world, "state"),
		"PATH="+clitest.ToolPath, "NO_COLOR=1", "LC_ALL=C")
	cmd.Dir = world
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	started := time.Now()
	err := clitest.Run(cmd)
	result := storeTimingResult{wall: time.Since(started)}
	if cmd.ProcessState != nil {
		result.status = cmd.ProcessState.ExitCode()
	}
	if err != nil {
		if cmd.ProcessState == nil {
			t.Fatalf("%s %q did not run: %v", a.name, args, err)
		}
		line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()+stdout.String()), "\n")
		result.note = line
		if mustSucceed {
			t.Errorf("%s %q exited %d: %s", a.name, args, result.status, line)
		}
	}
	return result
}

// logGoStoreSplit times the Go store in this process: a whole open of a new
// database, a whole open of a current one, a close with its checkpoint, and
// two of the store's own statements alone on the same engine.
func logGoStoreSplit(t *testing.T, log *storeTimingLog, freshSamples, warmSamples int) {
	t.Helper()
	ctx := t.Context()
	open := func(dir string) (*storage.Storage, time.Duration) {
		root := home.Root{Dir: dir, Database: home.DatabaseIn(dir), Config: filepath.Join(dir, "config.json")}
		started := time.Now()
		store, err := storage.Open(ctx, root)
		elapsed := time.Since(started)
		if err != nil {
			t.Fatalf("open the Go store in %s: %v", dir, err)
		}
		return store, elapsed
	}
	closeTimed := func(store *storage.Storage) time.Duration {
		started := time.Now()
		if err := store.Close(); err != nil {
			t.Fatalf("close the Go store: %v", err)
		}
		return time.Since(started)
	}
	var current string
	for sample := range freshSamples {
		dir := filepath.Join(t.TempDir(), "state")
		store, opened := open(dir)
		log.duration("go-in-process", "open-fresh-database", sample, opened)
		log.duration("go-in-process", "close-after-fresh", sample, closeTimed(store))
		current = dir
	}
	for sample := range warmSamples {
		store, opened := open(current)
		log.duration("go-in-process", "open-current-database", sample, opened)
		log.duration("go-in-process", "close-current", sample, closeTimed(store))
	}
	// The two statements storage.Open runs before its migration check
	// (store.go configureWAL and the FTS5 check), alone on a scratch database.
	for sample := range freshSamples {
		db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "scratch.db"))
		if err != nil {
			t.Fatal(err)
		}
		started := time.Now()
		var mode string
		if err := db.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&mode); err != nil {
			t.Fatal(err)
		}
		log.duration("go-in-process", "statement-journal-mode-wal-incl-connect", sample, time.Since(started))
		started = time.Now()
		if _, err := db.ExecContext(ctx, "CREATE VIRTUAL TABLE temp._tmt_fts5_check USING fts5(content); DROP TABLE temp._tmt_fts5_check;"); err != nil {
			t.Fatal(err)
		}
		log.duration("go-in-process", "statement-fts5-check", sample, time.Since(started))
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

type storeTimingLog struct {
	t       *testing.T
	summary *os.File
}

func newStoreTimingLog(t *testing.T) *storeTimingLog {
	log := &storeTimingLog{t: t}
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		if file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0); err == nil {
			log.summary = file
			t.Cleanup(func() { _ = file.Close() })
		}
	}
	return log
}

func (l *storeTimingLog) sample(arm, series string, sample int, result storeTimingResult) {
	line := fmt.Sprintf("STORE_OPEN_TIMING arm=%s series=%s sample=%d wall_ms=%.3f status=%d", arm, series, sample,
		float64(result.wall.Microseconds())/1000, result.status)
	if result.note != "" {
		line += fmt.Sprintf(" note=%q", result.note)
	}
	l.write(line)
}

func (l *storeTimingLog) duration(arm, series string, sample int, elapsed time.Duration) {
	l.write(fmt.Sprintf("STORE_OPEN_TIMING arm=%s series=%s sample=%d wall_ms=%.3f status=0", arm, series, sample,
		float64(elapsed.Microseconds())/1000))
}

func (l *storeTimingLog) write(line string) {
	l.t.Log(line)
	fmt.Fprintln(os.Stdout, line)
	if l.summary != nil {
		fmt.Fprintln(l.summary, line)
	}
}
