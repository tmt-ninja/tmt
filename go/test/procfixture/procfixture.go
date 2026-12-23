// Package procfixture writes the proc records that the Linux process reader
// uses, so that a test controls the boot time and each process's start ticks.
package procfixture

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// Proc is a private proc root.
type Proc struct {
	t    testing.TB
	Root string
	boot int64
}

// BootSeconds is the boot time of a new Proc.
const BootSeconds = 1_700_000_000

func New(t testing.TB) *Proc {
	t.Helper()
	p := &Proc{t: t, Root: t.TempDir(), boot: BootSeconds}
	p.StepClock(0)
	return p
}

// StepClock moves the wall clock. The kernel then reports a boot time that
// moved by the same amount, and every start tick stays as it was.
func (p *Proc) StepClock(seconds int64) {
	p.t.Helper()
	p.boot += seconds
	p.write("stat", fmt.Sprintf("cpu  1 2 3 4\nbtime %d\nprocesses 9\n", p.boot))
}

// Process writes or replaces one process record.
func (p *Proc) Process(pid, parent int, state byte, ticks uint64) {
	p.t.Helper()
	p.Threads(pid, parent, state, ticks, 1)
}

// Threads is Process with a thread count.
func (p *Proc) Threads(pid, parent int, state byte, ticks uint64, threads int) {
	p.t.Helper()
	p.write(filepath.Join(strconv.Itoa(pid), "stat"),
		fmt.Sprintf("%d (fixture) %c %d 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 %d 0 %d 0 0\n", pid, state, parent, threads, ticks))
}

func (p *Proc) write(name, body string) {
	p.t.Helper()
	path := filepath.Join(p.Root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		p.t.Fatal(err)
	}
}
