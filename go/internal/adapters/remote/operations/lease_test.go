package operations

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// A separate owner dies inside an actual invocation. The probe stays alive
// on the parent-owned gate, so an unlocked successor cannot pass by timing.
func TestInvocationLeaseAfterOwnerCrash(t *testing.T) {
	if mode := os.Getenv("TMT_TEST_LEASE_OWNER"); mode != "" {
		root := os.Getenv("TMT_TEST_LEASE_ROOT")
		if b, err := os.ReadFile(filepath.Join(root, "marker")); err != nil || string(b) != mode {
			t.Fatal("missing fixture marker")
		}
		err := remotestore.WithDoor(t.Context(), root, nil, func(_ *remotestore.Store, _ remotestore.MachineKey, lease *os.File) error {
			client, err := CoreAt(filepath.Join(root, "lease-core"))
			if err != nil {
				return err
			}
			if mode == "retained" {
				client = client.Serving(invoke.LaunchOptions{Lifetime: lease})
			}
			_, err = client.Capabilities(never)
			return err
		})
		t.Fatalf("owner unexpectedly returned: %v", err)
	}
	for _, mode := range []string{"unretained", "retained"} {
		t.Run(mode, func(t *testing.T) {
			root, err := os.MkdirTemp("/tmp", "r7lease-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(root)
			if err := os.WriteFile(filepath.Join(root, "marker"), []byte(mode), 0600); err != nil {
				t.Fatal(err)
			}
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(self, filepath.Join(root, "lease-core")); err != nil {
				t.Fatal(err)
			}
			gate, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(root, "gate"), Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, self, "-test.run=^TestInvocationLeaseAfterOwnerCrash$")
			cmd.Env = append(tmuxtest.GuardEnv(), "PATH=/usr/bin:/bin", "TMPDIR="+os.TempDir(), "HOME="+root, "TMT_HOME="+filepath.Join(root, "home"), "TMT_TEST_LEASE_OWNER="+mode, "TMT_TEST_LEASE_ROOT="+root)
			cmd.Stderr = os.Stderr
			if err := clitest.Start(cmd); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = cmd.Process.Kill()
					_ = cmd.Wait()
				}
			}()
			if err := gate.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			child, err := gate.AcceptUnix()
			if err != nil {
				t.Fatal(err)
			}
			defer child.Close()
			if err := child.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
				t.Fatal(err)
			}
			if err := cmd.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			if cmd.Wait() == nil {
				t.Fatal("owner exited normally")
			}
			check := func(busy bool) {
				t.Helper()
				store, err := remotestore.OpenServing(ctx, root)
				if store != nil {
					defer store.Close()
				}
				if busy {
					if errorCode(remotestore.DoorError(err)) != "REMOTE_ALREADY_SERVING" {
						t.Fatalf("lease escaped: %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			}
			check(mode == "retained")
			if _, err := child.Write([]byte{1}); err != nil {
				t.Fatal(err)
			}
			var ack [1]byte
			if _, err := child.Read(ack[:]); err != nil || ack[0] != 2 {
				t.Fatalf("child did not release lease: %v", err)
			}
			check(false)
		})
	}
}

// TestInvocationLeaseEndsWithTheCall: a process the Core child leaves
// running, as a first tmux server would be, must not keep the door's lease
// after the call returns.
func TestInvocationLeaseEndsWithTheCall(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "r7lease-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(root, "lease-core")); err != nil {
		t.Fatal(err)
	}
	gate, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(root, "gate"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer gate.Close()
	// The Core peer and its grandchild inherit this private world.
	for key, value := range map[string]string{"PATH": "/usr/bin:/bin", "HOME": root,
		"TMT_HOME": filepath.Join(root, "home"), "TMT_TEST_LEASE_OWNER": "outlived"} {
		t.Setenv(key, value)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	err = remotestore.WithDoor(ctx, root, nil, func(_ *remotestore.Store, _ remotestore.MachineKey, lease *os.File) error {
		client, err := CoreAt(filepath.Join(root, "lease-core"))
		if err != nil {
			return err
		}
		_, err = client.Serving(invoke.LaunchOptions{Lifetime: lease}).Capabilities(never)
		if errorCode(err) != "REMOTE_CORE_UNAVAILABLE" {
			t.Errorf("the outliving peer answered unexpectedly: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	grandchild, err := gate.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer grandchild.Close()
	if err := grandchild.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	// The grandchild is connected and waits for this test, so it is alive.
	store, err := remotestore.OpenServing(ctx, root)
	if err != nil {
		t.Fatalf("a process outliving the call kept the lease: %v", err)
	}
	store.Close()
	if _, err := grandchild.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	var ack [1]byte
	if _, err := grandchild.Read(ack[:]); err != nil || ack[0] != 2 {
		t.Fatalf("grandchild did not finish: %v", err)
	}
}

// leasePeer is the private Core peer. Like the tmt entry it first runs
// RetainForCallOnly. The retained peer then closes the inherited lease
// explicitly, so a successful response after the probe establishes it
// survived owner death. The outlived peer starts a grandchild and returns.
func leasePeer() int {
	invoke.RetainForCallOnly()
	mode := os.Getenv("TMT_TEST_LEASE_OWNER")
	if mode == "outlived" {
		grandchild := exec.Command(os.Args[0])
		grandchild.Env = append(os.Environ(), "TMT_TEST_LEASE_OWNER=grandchild")
		if clitest.Start(grandchild) != nil {
			return 1
		}
		return 0
	}
	c, err := net.DialTimeout("unix", filepath.Join(filepath.Dir(os.Args[0]), "gate"), 5*time.Second)
	if err != nil {
		return 1
	}
	defer c.Close()
	if c.SetDeadline(time.Now().Add(10*time.Second)) != nil {
		return 1
	}
	var b [1]byte
	if _, err := c.Read(b[:]); err != nil || b[0] != 1 {
		return 1
	}
	if mode == "retained" {
		f := os.NewFile(3, "inherited lease")
		if f == nil || f.Close() != nil {
			return 1
		}
	}
	if _, err := c.Write([]byte{2}); err != nil {
		return 1
	}
	return 0
}
