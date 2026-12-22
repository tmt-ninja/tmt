// Command gated-notice-cli is the CLI whose detached notice workers can be
// held before they start, like a worker on a loaded machine, or made to fail.
package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/cli"
)

func main() {
	args := os.Args[1:]
	gate := os.Getenv("TMT_FIXTURE_WORKER_GATE")
	if gate != "" && len(args) > 0 && (args[0] == "__reply-notice-worker" || args[0] == "__request-observer") {
		if _, err := os.Stat(filepath.Join(gate, "broken")); err == nil {
			os.Exit(1)
		}
		if err := os.WriteFile(filepath.Join(gate, "worker-"+strconv.Itoa(os.Getpid())), nil, 0600); err != nil {
			os.Exit(1)
		}
		// Bounded, so a failed test leaves no worker behind.
		for end := time.Now().Add(time.Minute); ; time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(gate, "hold")); errors.Is(err, fs.ErrNotExist) {
				break
			}
			if time.Now().After(end) {
				os.Exit(1)
			}
		}
	}
	os.Exit(cli.ProcessMain(args, os.Stdout, os.Stderr))
}
