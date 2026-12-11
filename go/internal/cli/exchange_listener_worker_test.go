package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const exchangeListenerWorkerEnv = "TMT_GO_TEST_EXCHANGE_LISTENER_WORKER"

type exchangeListenerReady struct {
	Identity  core.IdentityID
	Watermark uint64
}

type exchangeRetirementGate struct {
	readyRead, readyWrite     *os.File
	releaseRead, releaseWrite *os.File
}

func newExchangeRetirementGate(t *testing.T) *exchangeRetirementGate {
	t.Helper()
	pipe := func() (*os.File, *os.File) {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = read.Close()
			_ = write.Close()
		})
		return read, write
	}
	readyRead, readyWrite := pipe()
	releaseRead, releaseWrite := pipe()
	return &exchangeRetirementGate{readyRead, readyWrite, releaseRead, releaseWrite}
}

func (g *exchangeRetirementGate) wait(ctx context.Context, identity core.IdentityID) error {
	// The child now owns these two descriptors. Closing the parent's
	// duplicates lets a failed child signal EOF instead of a timeout.
	_ = g.readyWrite.Close()
	_ = g.releaseRead.Close()
	readyContext, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	deadline, _ := readyContext.Deadline()
	if err := g.readyRead.SetReadDeadline(deadline); err != nil {
		return err
	}
	var ready exchangeListenerReady
	if err := json.NewDecoder(g.readyRead).Decode(&ready); err != nil ||
		ready.Identity != identity || ready.Watermark != 0 {
		return fmt.Errorf("listener readiness = %+v, %v; want the original %s and empty attention", ready, err, identity)
	}
	return nil
}

func (g *exchangeRetirementGate) release(t *testing.T, ctx context.Context) {
	t.Helper()
	deadline, _ := ctx.Deadline()
	if err := g.releaseWrite.SetWriteDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if _, err := g.releaseWrite.Write([]byte{'1'}); err != nil {
		t.Fatal(err)
	}
	if err := g.releaseWrite.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestExchangeListenerRetirementWorker is the child-only composition. It runs
// the ordinary request path with one decorator on a real attention read.
func TestExchangeListenerRetirementWorker(t *testing.T) {
	if os.Getenv(exchangeListenerWorkerEnv) != "1" {
		return
	}
	os.Exit(runExchangeListenerRetirementWorker(t))
}

func runExchangeListenerRetirementWorker(t *testing.T) int {
	separator := slices.Index(os.Args, "--")
	if separator < 0 {
		t.Fatal("missing listener worker arguments")
	}
	inv, failure := parse(os.Args[separator+1:])
	if failure != nil {
		t.Fatal(failure)
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := home.Resolve(os.LookupEnv, userHome)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ready := os.NewFile(3, "listener-ready")
	release := os.NewFile(4, "listener-release")
	defer ready.Close()
	defer release.Close()
	gated := &listenAfterFirstWatermark{
		RequestService: storage.NewRequestService(store, wallClock{}),
		afterRead: func(id core.IdentityID, watermark uint64) {
			if err := json.NewEncoder(ready).Encode(exchangeListenerReady{id, watermark}); err != nil {
				t.Fatal(err)
			}
			var token [1]byte
			if _, err := io.ReadFull(release, token[:]); err != nil || token[0] != '1' {
				t.Fatalf("listener release = %q, %v", token, err)
			}
		},
	}
	app := application{store: store, requests: gated}
	report := app.runRequest(t.Context(), resolvedRoot(root), inv, os.Stderr)
	return publish(os.Stdout, os.Stderr, report, true)
}

// Native parity runs on Linux. The Rust listener enters its self-pipe poll
// only after selecting the identity; the Go scheduler does not have this
// kernel readiness signal.
func waitNativeExchangeListenerPoll(t *testing.T, ctx context.Context, pid int, done <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	path := filepath.Join("/proc", strconv.Itoa(pid), "wchan")
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		data, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(data), "poll") {
			return
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		select {
		case <-done:
			t.Fatal("native listener exited before selecting its identity")
		case <-ctx.Done():
			t.Fatal("native listener did not reach its interrupt poll")
		case <-tick.C:
		}
	}
}
