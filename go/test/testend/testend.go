//go:build darwin || linux

// Package testend ends what a test process starts. It is the one owner of that:
// a process of its own, the keeper, waits until the test process is done or
// gone, whichever way it went (its end, a panic, a time limit, an interrupt or
// a kill), ends every program that belongs to the run and removes the run's
// folder. t.Cleanup stays the way to end things during a run; none of it runs
// in a process that is stopped.
//
// A program belongs to the run when the test process or another program that
// belongs started it, which the keeper looks at while the tests run; when it
// carries the run's mark in its environment; or when it was started from a file
// in the run's folder. The mark is a path with a random name, so no program
// outside the run can have it. The keeper uses no tmux command: it ends a tmux
// server like any other program, by its process ID and start time.
package testend

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	keeperEnv  = "TMT_TEST_END_KEEPER"
	keeperName = "test-end-keeper"
	// The run's folder is short, because sockets lie in it.
	folderBase, folderName = "/tmp", "tmt"
	// The test process says that it is done, and is not ended itself.
	done = "done"
	// within bounds how long the keeper tries to end the programs.
	within = 10 * time.Second
	// lookEvery is how often it looks for what the test process has started.
	lookEvery = 250 * time.Millisecond
)

// Run is one test process with its folder.
type Run struct {
	// Folder holds every file of the run.
	Folder string
	keeper *exec.Cmd
	hold   io.WriteCloser
	said   *bytes.Buffer
}

// Begin makes the run's folder and starts its keeper. mark is the environment
// variable whose value, a path in the folder, marks the run's programs.
func Begin(mark, name string) (*Run, error) {
	folder, err := os.MkdirTemp(folderBase, folderName)
	if err != nil {
		return nil, err
	}
	r := &Run{Folder: folder, said: &bytes.Buffer{}}
	if err := r.start(mark + "=" + filepath.Join(folder, name)); err != nil {
		return nil, errors.Join(err, os.RemoveAll(folder))
	}
	return r, nil
}

func (r *Run) start(mark string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	r.keeper = &exec.Cmd{Path: self, Args: []string{keeperName, strconv.Itoa(os.Getpid()), r.Folder}, Dir: "/",
		Env: []string{keeperEnv + "=" + mark}, Stdout: r.said,
		// An interrupt of the terminal's programs must not reach it.
		SysProcAttr: &syscall.SysProcAttr{Setsid: true}}
	// Only this process holds the other end, so it closes with the process.
	if r.hold, err = r.keeper.StdinPipe(); err != nil {
		return err
	}
	return r.keeper.Start()
}

// End ends the run's programs and removes its folder. The answer names the
// programs that the tests had left.
func (r *Run) End() (left string, err error) {
	_, err = io.WriteString(r.hold, done)
	err = errors.Join(err, r.hold.Close(), r.keeper.Wait())
	if err != nil {
		return "", fmt.Errorf("end the test's programs: %w: %s", err, r.said)
	}
	return r.said.String(), nil
}

// The keeper is the test binary itself, before any of its tests or its TestMain.
func init() {
	mark := os.Getenv(keeperEnv)
	if mark == "" || len(os.Args) != 3 {
		return
	}
	owner, err := strconv.Atoi(os.Args[1])
	if err != nil {
		os.Exit(2)
	}
	os.Exit(keep(mark, owner, os.Args[2]))
}

func keep(mark string, owner int, folder string) int {
	k := keeper{mark: mark, folder: folder, self: os.Getpid(), owner: owner, known: map[int]string{}}
	said := make(chan string, 1)
	go func() {
		all, _ := io.ReadAll(os.Stdin)
		said <- string(all)
	}()
	for waiting := true; waiting; {
		select {
		case answer := <-said:
			waiting = false
			if answer != done {
				k.owner = 0
			}
		case <-time.After(lookEvery):
			if all, err := programs(); err == nil {
				k.remember(k.started(all, false))
			}
		}
	}
	failure := errors.Join(k.end(), remove(folder))
	// After a kill nobody reads this.
	for _, name := range k.ended {
		fmt.Println(name)
	}
	if failure != nil {
		fmt.Println(failure)
		return 1
	}
	return 0
}

// program is one process as the system reports it.
type program struct {
	pid, parent int
	start       string // tells a process from a later one with the same ID
	gone        bool   // ended, and only its parent has not asked yet
}

type keeper struct {
	mark, folder string
	self, owner  int            // owner is 0 when the test process is gone
	known        map[int]string // the start of each program that belongs, by ID
	ended        []string
}

// end stops the run's programs until two looks in a row find none: one that
// is being stopped may just have started another.
func (k *keeper) end() error {
	limit := time.Now().Add(within)
	for clear := 0; clear < 2; time.Sleep(20 * time.Millisecond) {
		all, err := programs()
		if err != nil {
			return err
		}
		mine := k.started(all, true)
		if len(mine) == 0 {
			clear++
			continue
		}
		clear = 0
		if time.Now().After(limit) {
			return fmt.Errorf("%d programs of the run in %s still run", len(mine), k.folder)
		}
		for _, p := range mine {
			name := describe(p.pid)
			// The ID may be another program's by now.
			if now, err := look(p.pid); err != nil || now.start != p.start {
				continue
			}
			// A suspended program ends with this signal too.
			if syscall.Kill(p.pid, syscall.SIGKILL) == nil && !slices.Contains(k.ended, name) {
				k.ended = append(k.ended, name)
			}
		}
		k.remember(mine)
	}
	return nil
}

func (k *keeper) remember(found []program) {
	clear(k.known)
	for _, p := range found {
		k.known[p.pid] = p.start
	}
}

// started is what the test process started, itself or through a program that
// belongs, and that still runs. With marks it also finds what lost its parent
// before the keeper saw it.
func (k *keeper) started(all []program, marks bool) []program {
	children := map[int][]program{}
	var found, open []program
	for _, p := range all {
		children[p.parent] = append(children[p.parent], p)
		if !p.gone && (k.owner != 0 && p.parent == k.owner || k.known[p.pid] == p.start || marks && k.marked(p.pid)) {
			open = append(open, p)
		}
	}
	taken := map[int]bool{k.self: true, k.owner: true, 0: true, 1: true}
	for len(open) > 0 {
		p := open[0]
		open = open[1:]
		if taken[p.pid] {
			continue
		}
		taken[p.pid] = true
		// The keeper of a test process that a test started ends by itself.
		if argv, _ := words(p.pid); marks && len(argv) > 0 && argv[0] == keeperName {
			continue
		}
		if !p.gone {
			found = append(found, p)
		}
		open = append(open, children[p.pid]...)
	}
	return found
}

func (k *keeper) marked(pid int) bool {
	argv, env := words(pid)
	return slices.Contains(env, k.mark) || startedFrom(k.folder, argv)
}

// startedFrom reports whether argv runs a file in folder, by itself or as a
// shell's script. macOS does not show the environment of a system's program,
// and a shell that lost its parent has no other sign.
func startedFrom(folder string, argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	file := argv[0]
	if slices.Contains([]string{"sh", "bash", "dash", "zsh"}, strings.TrimPrefix(filepath.Base(file), "-")) && len(argv) > 1 {
		file = argv[1]
	}
	for _, root := range []string{folder, "/private" + folder} {
		if strings.HasPrefix(file, root+"/") {
			return true
		}
	}
	return false
}

func describe(pid int) string {
	argv, _ := words(pid)
	name := "?"
	if len(argv) > 0 {
		name = filepath.Base(argv[0])
	}
	return fmt.Sprintf("%s (%d)", name, pid)
}

// remove takes the run's folder away, also what a test made unreadable. A
// program that just ended may still have a file on its way.
func remove(folder string) error {
	if filepath.Dir(folder) != folderBase || !strings.HasPrefix(filepath.Base(folder), folderName) {
		return fmt.Errorf("%s is no folder of a test run", folder)
	}
	var err error
	for range 10 {
		if err = os.RemoveAll(folder); err == nil {
			return nil
		}
		_ = filepath.WalkDir(folder, func(path string, entry fs.DirEntry, _ error) error {
			if entry != nil && entry.IsDir() {
				_ = os.Chmod(path, 0o700)
			}
			return nil
		})
		time.Sleep(20 * time.Millisecond)
	}
	return err
}
