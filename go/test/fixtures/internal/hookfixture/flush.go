// Package hookfixture shares the private hook-flush barrier between fixtures.
package hookfixture

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
)

func QueueVersion() string {
	return strconv.Itoa(storage.HookQueueSchemaVersion)
}

func Flush(node, script, directory string) (string, error) {
	cmd := exec.Command(node, script, directory, QueueVersion())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if cmd.ProcessState == nil && err != nil {
		return err.Error(), err
	}
	return stderr.String(), err
}

// WaitQueue is the Go form of the Node barrier for tests without Node: it
// returns once the private hook queue in directory holds no pending write.
// An absent queue or another queue schema falls back to direct writes, as
// the Node barrier does. Polling is bounded by ten seconds, and a timeout
// says what the queue and its flushers left behind.
func WaitQueue(directory string) error {
	return waitQueue(directory, 10*time.Second)
}

func waitQueue(directory string, bound time.Duration) error {
	queue := filepath.Join(directory, "hook-writes.db")
	if _, err := os.Stat(queue); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	dsn := url.URL{Scheme: "file", Path: queue, RawQuery: "mode=ro&_pragma=busy_timeout(200)"}
	database, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return err
	}
	defer database.Close()
	deadline := time.Now().Add(bound)
	// A flusher holding the write lock means the queue is still draining.
	busy := func(err error) bool {
		return err != nil && (strings.Contains(err.Error(), "locked") || strings.Contains(err.Error(), "busy"))
	}
	for {
		var version int
		err := database.QueryRow("PRAGMA user_version").Scan(&version)
		if err == nil && version != storage.HookQueueSchemaVersion {
			return nil
		}
		var rows int64
		if err == nil {
			err = database.QueryRow("SELECT count(*) FROM hook_writes").Scan(&rows)
		}
		if err == nil && rows == 0 {
			return nil
		}
		if err != nil && !busy(err) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("queued Stop was not acknowledged: %s", describeQueue(database, directory, err))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// describeQueue reports counts and the flushers' own stage lines, which carry
// no path or provider input. No log means no flusher was started, or the one
// that ran finished; a log that is only its pid belongs to one still running
// or ended without a word.
func describeQueue(database *sql.DB, directory string, last error) string {
	var rows, committed int64
	queue := "unreadable"
	if err := database.QueryRow("SELECT count(*),coalesce(sum(committed),0) FROM hook_writes").Scan(&rows, &committed); err == nil {
		queue = fmt.Sprintf("rows=%d committed=%d", rows, committed)
	}
	logs, _ := filepath.Glob(filepath.Join(directory, "hook-flush-*.log"))
	var seen []string
	for _, path := range logs {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		seen = append(seen, strings.Join(strings.Fields(string(data[:min(len(data), 512)])), " "))
	}
	return fmt.Sprintf("queue %s, last read %v, flusher logs %d %q", queue, last, len(logs), seen)
}
