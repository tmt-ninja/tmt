//go:build nativecompat && colabstoreparity

package colabstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const peerRoot = "TMT_GO_COLAB_STORE_ROOT"
const peerOperation = "TMT_GO_COLAB_STORE_OPERATION"

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, os.Getenv(peerOperation) != "")) }

func TestColabStoreReopensAcrossNativeExecutables(t *testing.T) {
	if operation := os.Getenv(peerOperation); operation != "" {
		runGoStorePeer(t, os.Getenv(peerRoot), operation)
		return
	}
	rust := os.Getenv("TMT_GO_COLAB_STORE_RUST_PEER")
	if !filepath.IsAbs(rust) {
		t.Fatal("TMT_GO_COLAB_STORE_RUST_PEER must name the built native peer")
	}
	goPeer, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		name                    string
		rustWrites, rustReopens bool
	}{
		{"Rust-to-Go", true, false},
		{"Go-to-Rust", false, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			run := func(native bool, operation string) []byte {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				env := []string{
					"HOME=" + root,
					"TMPDIR=" + root,
					"TMT_HOME=" + filepath.Join(root, "native"),
					"TMT_GO_HOME=" + filepath.Join(root, "go"),
					"LC_ALL=C",
				}
				var cmd *exec.Cmd
				if native {
					cmd = exec.CommandContext(ctx, rust, root, operation)
				} else {
					cmd = exec.CommandContext(ctx, goPeer, "-test.run", "^TestColabStoreReopensAcrossNativeExecutables$")
					env = append(env, peerRoot+"="+root, peerOperation+"="+operation)
				}
				cmd.Dir = root
				cmd.Env = env
				output, err := clitest.CombinedOutput(cmd)
				if err != nil {
					t.Fatalf("%s native=%t: %v\n%s", operation, native, err, output)
				}
				if !native && operation != "write" {
					result, err := os.ReadFile(filepath.Join(root, "peer-result"))
					if err != nil {
						t.Fatal(err)
					}
					return result
				}
				return bytes.TrimSpace(output)
			}
			run(row.rustWrites, "write")
			path := filepath.Join(root, "colab", databaseName)
			before := storeBytes(t, path)
			var payloads []sql.NullString
			report := run(row.rustReopens, "read")
			var wire []*string
			if err := json.Unmarshal(report, &wire); err != nil {
				t.Fatalf("peer read %q: %v", report, err)
			}
			for _, payload := range wire {
				var value sql.NullString
				if payload != nil {
					value = sql.NullString{String: *payload, Valid: true}
				}
				payloads = append(payloads, value)
			}
			want := []sql.NullString{{}, {}, {String: "opaque-ciphertext", Valid: true}}
			if !slices.Equal(payloads, want) {
				t.Fatalf("reopened payloads = %+v; want %+v", payloads, want)
			}
			if !bytes.Equal(storeBytes(t, path), before) {
				t.Fatal("read-only reopen changed database bytes")
			}
			if got := run(row.rustReopens, "replay"); string(got) != "replay" {
				t.Fatalf("pruned receipt replay = %q", got)
			}
			readStoreShape(t, path, 30, 1, 1)
			if backups := schemaBackups(path); len(backups) != 0 {
				t.Fatalf("current-schema reopen created backups: %+v", backups)
			}
			if _, err := os.Stat(path + "-wal"); !os.IsNotExist(err) {
				t.Fatalf("DELETE-mode reopen left WAL: %v", err)
			}
		})
	}
}

func runGoStorePeer(t *testing.T, root, operation string) {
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
		s, err = WriteExisting(ctx, root)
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
