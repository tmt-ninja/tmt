// Deterministic caller and process-shape fixture for native and Docker tests.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/sys"
	"golang.org/x/sys/unix"
)

const fixtureThreadID = "11111111-1111-4111-8111-111111111111"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "fixture mode is required")
		return 1
	}

	switch args[0] {
	case "neutral-stop-residents":
		if err := stopResidents(args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "Nested CLI process cleanup:", err)
			return 1
		}
		return 0
	case "neutral-setup":
		if err := startNeutralSupervisor(args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "Start neutral supervisor:", err)
			return 1
		}
		return 0
	case "neutral-supervise":
		if len(args) >= 4 {
			return controlResult(args[2], func(control *net.UnixConn) error {
				return supervise(control, args[1], args[2:])
			})
		}
	case "neutral-execute":
		if len(args) >= 4 {
			return controlResult(args[1], func(control *net.UnixConn) error {
				return executeNeutral(control, args[2:])
			})
		}
	case "app-server", "--no-daemon", "orphan":
		if len(args) >= 2 {
			return runProviderShape(args[0], args[1:])
		}
	}
	fmt.Fprintln(os.Stderr, "invalid fixture arguments")
	return 1
}

func startNeutralSupervisor(args []string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(executable, append([]string{"neutral-supervise", strconv.Itoa(os.Getpid())}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	// Exit while the supervisor still holds the launcher's output streams.
	return cmd.Process.Release()
}

func controlResult(socket string, action func(*net.UnixConn) error) int {
	control, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		fmt.Fprintln(os.Stderr, "Connect fixture control:", err)
		return 1
	}
	defer control.Close()
	if err := action(control); err != nil {
		code := "NEUTRAL_PARENT_FAILED"
		var errno syscall.Errno
		if errors.As(err, &errno) {
			if name := unix.ErrnoName(errno); name != "" {
				code = name
			}
		}
		_ = json.NewEncoder(control).Encode(map[string]any{"error": map[string]string{"message": err.Error(), "code": code}})
		return 1
	}
	return 0
}

func supervise(control *net.UnixConn, setupPID string, args []string) error {
	parent, err := strconv.Atoi(setupPID)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(time.Second)
	for os.Getppid() == parent {
		if !time.Now().Before(deadline) {
			return errors.New("Neutral parent was not adopted.")
		}
		time.Sleep(time.Millisecond)
	}
	if os.Getppid() != 1 {
		return errors.New("Neutral parent requires adoption by PID 1.")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(executable, append([]string{"neutral-execute"}, args...)...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	sys.OwnProcessGroup(cmd)
	err = cmd.Run()
	if err != nil && cmd.ProcessState == nil {
		return err
	}
	value, signaled, ok := sys.ProcessExitStatus(cmd.ProcessState)
	if !ok {
		return errors.New("Could not read selected executable status.")
	}
	result := map[string]any{"status": nil, "signal": nil}
	if signaled {
		result["signal"] = unix.SignalName(syscall.Signal(value))
	} else {
		result["status"] = value
	}
	return json.NewEncoder(control).Encode(result)
}

func executeNeutral(control *net.UnixConn, args []string) error {
	if err := json.NewEncoder(control).Encode(map[string]int{"group": os.Getpid()}); err != nil {
		return err
	}
	if err := acknowledge(control); err != nil {
		return err
	}

	var input *os.File
	var err error
	switch args[0] {
	case "input":
		input, err = control.File()
	case "ignore":
		input, err = os.Open(os.DevNull)
	default:
		return errors.New("Invalid neutral-parent input mode.")
	}
	if err != nil {
		return err
	}
	defer input.Close()
	if err := unix.Dup2(int(input.Fd()), 0); err != nil {
		return err
	}
	cmd := exec.Command(args[1], args[2:]...)
	if cmd.Err != nil {
		return cmd.Err
	}
	return unix.Exec(cmd.Path, cmd.Args, cmd.Environ())
}

// Read only the acknowledgement, leaving any already-buffered data in the
// socket for the selected executable to read as stdin.
func acknowledge(reader io.Reader) error {
	var token [6]byte
	if _, err := io.ReadFull(reader, token[:]); err != nil {
		return err
	}
	if string(token[:]) != "ready\n" {
		return errors.New("Invalid CLI group acknowledgement.")
	}
	return nil
}

func runProviderShape(mode string, args []string) int {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "CODEX_THREAD_ID="+fixtureThreadID)
	if mode == "orphan" {
		if cmd.Err != nil {
			fmt.Fprintln(os.Stderr, "Exec fixture:", cmd.Err)
			return 1
		}
		if err := unix.Exec(cmd.Path, cmd.Args, cmd.Environ()); err != nil {
			fmt.Fprintln(os.Stderr, "Exec fixture:", err)
		}
		return 1
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	_ = cmd.Run()
	if status := cmd.ProcessState; status != nil && status.ExitCode() >= 0 {
		return status.ExitCode()
	}
	return 1
}
