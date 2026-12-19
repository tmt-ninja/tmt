// Package colabpages runs Colab's tests with its page store off and on (#8101).
package colabpages

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
)

const storeOn = "TMT_TEST_COLAB_PAGE_STORE"

// Env is what a test gives a process of its own, so that the page store is on
// there as well.
func Env() []string {
	if os.Getenv(storeOn) == "" {
		return nil
	}
	return []string{storeOn + "=1"}
}

// RemoveAll removes a data folder of a test with its keys, which lie beside it.
func RemoveAll(root string) error {
	return errors.Join(os.RemoveAll(root), os.RemoveAll(root+".keys"))
}

// On turns the page store on in an executable for browser tests, which ends as
// soon as anything goes wrong in it.
func On() {
	pageowner.ForTests = func(err error) {
		fmt.Fprintf(os.Stderr, "FAIL: page store: %v\n%s", err, debug.Stack())
		os.Exit(1)
	}
}

var failed atomic.Bool

// Run turns the page store on where the process runs with it. Anything that
// goes wrong in it is a failure of the process.
func Run(main func() int) int {
	if Env() == nil {
		return main()
	}
	pagestore.FastForTests = true // its own tests keep the wait for the disk
	pageowner.ForTests = func(err error) {
		failed.Store(true)
		fmt.Fprintf(os.Stderr, "FAIL: page store: %v\n%s", err, debug.Stack())
	}
	status := main()
	if status == 0 && failed.Load() {
		return 1
	}
	return status
}

// Twice runs a package's tests, and beside them the same tests with the page
// store on. Every output they expect holds for both.
func Twice(tests func() int) int {
	if Env() != nil {
		return Run(tests)
	}
	var args []string
	for _, arg := range os.Args[1:] {
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		switch name {
		case "test.bench", "test.list":
			return tests() // there is nothing to compare
		case "test.testlogfile", "test.coverprofile", "test.gocoverdir":
			continue // one process writes these
		}
		args = append(args, arg)
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var out bytes.Buffer
	again := exec.Command(exe, args...)
	again.Env = append(os.Environ(), storeOn+"=1")
	again.Stdout, again.Stderr = &out, &out
	if err = again.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	status := tests()
	if err = again.Wait(); err != nil {
		fmt.Printf("With the page store on:\n%s", out.Bytes())
		if exit := (*exec.ExitError)(nil); !errors.As(err, &exit) {
			fmt.Fprintln(os.Stderr, err)
		}
		return 1
	}
	return status
}
