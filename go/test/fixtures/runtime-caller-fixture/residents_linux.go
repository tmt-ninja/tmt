package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
)

var errCleanupInput = errors.New("Invalid cleanup request.")

// Pin every process before validating the launch session, start token, UID
// and sandbox root. Refuse the entire set before sending any signal if a
// living process fails proof. A pidfd prevents signaling a recycled PID.
func signalResidents(args []string, dumpExecutable string) error {
	if len(args) < 3 || !filepath.IsAbs(args[0]) {
		return errCleanupInput
	}
	budget, err := strconv.ParseUint(args[2], 10, 64)
	if err != nil || budget == 0 || budget > 1000 {
		return errCleanupInput
	}
	deadline := time.Now().Add(time.Duration(budget) * time.Millisecond)
	var selected os.FileInfo
	if dumpExecutable != "" {
		selected, err = os.Stat(dumpExecutable)
		if err != nil {
			return err
		}
	}
	var targets []*process.PinnedProcess
	defer func() {
		for _, target := range targets {
			_ = target.Close()
		}
	}()
	for _, arg := range args[3:] {
		pidText, start, ok := strings.Cut(arg, ":")
		pid, err := strconv.ParseInt(pidText, 10, 32)
		if !ok || err != nil || pid <= 1 {
			return errCleanupInput
		}
		target, err := process.PinProcess(int(pid))
		if errors.Is(err, os.ErrProcessDone) {
			continue
		}
		if err != nil {
			return err
		}
		if err := verifyResident(int(pid), args[0], args[1], start); err != nil {
			exited := false
			if errors.Is(err, os.ErrNotExist) {
				exited, _ = target.Exited(0)
			}
			_ = target.Close()
			if exited {
				continue
			}
			return err
		}
		if selected != nil {
			// Only the selected Core binary, never arbitrary extension peers.
			image, err := os.Stat(filepath.Join("/proc", pidText, "exe"))
			if err != nil || !os.SameFile(selected, image) {
				_ = target.Close()
				continue
			}
		}
		targets = append(targets, target)
	}
	if selected != nil {
		for _, target := range targets {
			if err := target.Quit(); err != nil {
				return err
			}
		}
		return nil // A dump is never cleanup evidence.
	}
	for _, target := range targets {
		if err := target.Kill(); err != nil {
			return err
		}
	}
	for _, target := range targets {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return errors.New("Resident is still live.")
		}
		exited, err := target.Exited(remaining)
		if err != nil {
			return err
		}
		if !exited {
			return errors.New("Resident is still live.")
		}
	}
	return nil
}

func verifyResident(pid int, root, session, start string) error {
	proc := filepath.Join("/proc", strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(proc, "stat"))
	if err != nil {
		return err
	}
	text := string(stat)
	end := strings.LastIndex(text, ") ")
	if end < 0 {
		return errCleanupInput
	}
	fields := strings.Fields(text[end+2:])
	owner, err := process.ProcessOwner(pid)
	if err != nil {
		return err
	}
	cwd, err := os.Readlink(filepath.Join(proc, "cwd"))
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(root, cwd)
	if err != nil {
		return fmt.Errorf("compare resident root: %w", err)
	}
	if len(fields) <= 19 || fields[3] != session || fields[19] != start ||
		owner != uint32(os.Geteuid()) || relative == ".." || strings.HasPrefix(relative, "../") {
		return errors.New("Resident identity no longer matches.")
	}
	return nil
}
