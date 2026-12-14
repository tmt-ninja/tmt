package cli

import (
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Spawn during publication of a real one-shot API response. The probe has
// its own socket, so Core's captured streams can reach EOF while it lives.
type leaseResponse func() error

func (start leaseResponse) Write(p []byte) (int, error) {
	if err := start(); err != nil {
		return 0, err
	}
	return os.Stdout.Write(p)
}

func TestAPICallDoesNotPassLeaseToGrandchild(t *testing.T) {
	const role = "TMT_TEST_API_LEASE_ROLE"
	const gate = "TMT_TEST_API_LEASE_GATE"
	const run = "-test.run=^TestAPICallDoesNotPassLeaseToGrandchild$"
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	switch os.Getenv(role) {
	case "probe":
		c, err := net.DialTimeout("unix", os.Getenv(gate), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if err := c.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
			t.Fatal(err)
		}
		var b [1]byte
		if _, err := io.ReadFull(c, b[:]); err != nil {
			t.Fatal(err)
		}
		if _, err := c.Write(b[:]); err != nil {
			t.Fatal(err)
		}
		return
	case "core":
		start := sync.OnceValue(func() error {
			probe := exec.Command(self, run)
			probe.Env = append(tmuxtest.GuardEnv(), "HOME="+os.Getenv("HOME"),
				"TMT_HOME="+os.Getenv("TMT_HOME"), role+"=probe", gate+"="+os.Getenv(gate))
			if err := clitest.Start(probe); err != nil {
				return err
			}
			return probe.Process.Release()
		})
		if status := ProcessMain([]string{"api"}, leaseResponse(start), os.Stderr); status != 0 {
			t.Fatalf("api status %d", status)
		}
		return
	}
	root, err := os.MkdirTemp("/tmp", "api-lease-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	path := filepath.Join(root, "gate")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	deadline := time.Now().Add(30 * time.Second)
	err = remotestore.WithDoor(t.Context(), root, nil, func(_ *remotestore.Store, _ remotestore.MachineKey, lease *os.File) error {
		out, failure := invoke.Run(invoke.Request{
			Program: self, Args: []string{run}, Deadline: deadline, MaxStreamBytes: 1 << 20,
			Input: []byte(`{"version":1,"operation":"capabilities","input":{}}`),
			Launch: invoke.LaunchOptions{Lifetime: lease, Environment: invoke.Environment{
				Kind: invoke.InheritWith, Values: [][2]string{{role, "core"}, {gate, path}},
			}},
		}, nil)
		if failure != nil {
			return failure
		}
		if !out.Status.Success() {
			t.Fatalf("Core failed: %s %s", out.Stdout, out.Stderr)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	c, err := listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	// Both the owner and Core have released their copies. Demand a live
	// reply after trying the lock so early probe exit cannot fake success.
	next, lockErr := remotestore.OpenServing(t.Context(), root)
	if next != nil {
		defer next.Close()
	}
	if _, err := c.Write([]byte{42}); err != nil {
		t.Fatal(err)
	}
	var reply [1]byte
	if _, err := io.ReadFull(c, reply[:]); err != nil || reply[0] != 42 {
		t.Fatalf("grandchild did not survive the call: %v", err)
	}
	if _, err := c.Read(reply[:]); err != io.EOF {
		t.Fatalf("grandchild did not close its gate: %v", err)
	}
	if lockErr != nil {
		t.Fatalf("grandchild retained the serve lease: %v", lockErr)
	}
}
