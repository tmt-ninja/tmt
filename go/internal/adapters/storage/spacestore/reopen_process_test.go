package colabstore

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/schemacopy"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const peerRoot = "TMT_GO_COLAB_STORE_ROOT"
const peerOperation = "TMT_GO_COLAB_STORE_OPERATION"

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, os.Getenv(peerOperation) != "")) }

// A store written by one process reads back in another, read only and byte for
// byte, and replays there without a new row.
func TestColabStoreReopensAcrossProcesses(t *testing.T) {
	if operation := os.Getenv(peerOperation); operation != "" {
		runStorePeer(t, os.Getenv(peerRoot), operation)
		return
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := func(operation string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, self, "-test.run", "^TestColabStoreReopensAcrossProcesses$")
		cmd.Dir = root
		cmd.Env = []string{
			"HOME=" + root,
			"TMPDIR=" + os.TempDir(),
			"TMT_HOME=" + filepath.Join(root, "native"),
			"TMT_GO_HOME=" + filepath.Join(root, "go"),
			"LC_ALL=C",
			peerRoot + "=" + root,
			peerOperation + "=" + operation,
		}
		if output, err := clitest.CombinedOutput(cmd); err != nil {
			t.Fatalf("%s: %v\n%s", operation, err, output)
		}
		if operation == "write" {
			return nil
		}
		return storeBytes(t, filepath.Join(root, "peer-result"))
	}
	run("write")
	path := filepath.Join(root, "colab", databaseName)
	before := storeBytes(t, path)
	if got, want := string(run("read")), `[null,null,"opaque-ciphertext"]`; got != want {
		t.Fatalf("reopened payloads = %s, want %s", got, want)
	}
	if !bytes.Equal(storeBytes(t, path), before) {
		t.Fatal("read-only reopen changed database bytes")
	}
	if got := run("replay"); string(got) != "replay" {
		t.Fatalf("pruned receipt replay = %q", got)
	}
	readStoreShape(t, path, 30, 1, 1)
	if backups := schemacopy.List(path); len(backups) != 0 {
		t.Fatalf("current-schema reopen created backups: %+v", backups)
	}
	if _, err := os.Stat(path + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("DELETE-mode reopen left WAL: %v", err)
	}
}

func runStorePeer(t *testing.T, root, operation string) {
	t.Helper()
	ctx := t.Context()
	var s *Store
	var err error
	switch operation {
	case "write":
		s, err = Open(ctx, root, nil)
	case "read":
		s, err = Read(ctx, root)
	case "replay":
		s, err = writeExisting(ctx, root)
	default:
		t.Fatalf("unexpected fixture operation %q", operation)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var report []byte
	switch operation {
	case "write":
		if err := s.CreatePage(ctx, "page"); err != nil {
			t.Fatal(err)
		}
		for i, namespace := range []Namespace{Content, Own, Content} {
			mustAppend(t, s, fixtureEnvelope(uint64(i+1), namespace), New)
		}
		for i, namespace := range []Namespace{Content, Own} {
			cp := fixtureEnvelope(2, namespace)
			cp.Previous, cp.Bytes = cp.Hash, []byte("namespace-checkpoint")
			for j := range cp.Hash {
				cp.Hash[j] = 8 + byte(i)
			}
			mustCheckpoint(t, s, cp, New)
		}
	case "read":
		if err := s.RequireCurrentSchema(ctx); err != nil {
			t.Fatal(err)
		}
		payloads := make([]*string, 3)
		for i := range payloads {
			e := fixtureEnvelope(uint64(i+1), Content)
			raw, err := s.Payload(ctx, e.Stream, e.Sequence)
			if err != nil {
				t.Fatal(err)
			}
			if raw != nil {
				value := string(raw)
				payloads[i] = &value
			}
		}
		report, err = json.Marshal(payloads)
		if err != nil {
			t.Fatal(err)
		}
	case "replay":
		mustAppend(t, s, fixtureEnvelope(1, Content), Replay)
		report = []byte("replay")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if report != nil {
		if err := os.WriteFile(filepath.Join(root, "peer-result"), report, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
