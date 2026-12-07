package workspace

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

func TestWorkspaceBuiltinPublicationMatchesMainRust(t *testing.T) {
	native := os.Getenv("TMT_GO_PARITY_NATIVE")
	if native == "" {
		t.Skip("set TMT_GO_PARITY_NATIVE to the main-derived Rust binary")
	}
	if !filepath.IsAbs(native) {
		t.Fatal("TMT_GO_PARITY_NATIVE must be absolute")
	}
	world, err := os.MkdirTemp("/tmp", "g4-bw-")
	if err != nil {
		t.Fatal(err)
	}
	nativeDir, goDir, userDir, bin := filepath.Join(world, "native"), filepath.Join(world, "go"),
		filepath.Join(world, "home"), filepath.Join(world, "bin")
	keep := false
	defer func() {
		if !keep {
			if err := os.RemoveAll(world); err != nil {
				t.Error(err)
			}
		}
	}()
	for _, dir := range []string{nativeDir, goDir, userDir, bin} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, utility := range []string{"ps", "sh"} {
		source, err := exec.LookPath(utility)
		if err != nil || !filepath.IsAbs(source) {
			t.Fatalf("fixture utility %s = %q (%v)", utility, source, err)
		}
		if err := os.Symlink(source, filepath.Join(bin, utility)); err != nil {
			t.Fatal(err)
		}
	}
	env := append(tmuxtest.GuardEnv(), "HOME="+userDir, "SHELL=/bin/sh", "PATH="+bin,
		"TMT_HOME="+nativeDir, "XDG_CONFIG_HOME="+filepath.Join(world, "config"),
		"CODEX_HOME="+filepath.Join(world, "codex"), "CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude"),
		"GEMINI_CLI_HOME="+filepath.Join(world, "gemini"))
	call := func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, native, args...)
		cmd.Dir, cmd.Env = world, env
		return clitest.CombinedOutput(cmd)
	}
	const name = "CodecWorker"
	fifo := filepath.Join(world, "keep-member-open")
	if out, err := exec.CommandContext(t.Context(), "/usr/bin/mkfifo", "-m", "600", fifo).CombinedOutput(); err != nil {
		t.Fatalf("create private member FIFO: %s (%v)", out, err)
	}
	defer func() {
		if err := closeBuiltinOracleFixture(filepath.Join(nativeDir, "pty")); err != nil {
			keep = true
			t.Errorf("private member cleanup unconfirmed, retained %s: %v", world, err)
		}
	}()
	// Keep the member alive until the exact supervisor is closed, even
	// after the attaching command closes its standard input.
	out, err := call("run", "--host", "pty", "--no-channel", "--save", name,
		"/bin/sh", "-c", `exec 3<>"$1"; IFS= read -r line <&3`, "sh", fifo)
	if err != nil {
		t.Fatalf("native built-in fixture: %s (%v)", out, err)
	}
	nativeRoot := home.Root{Dir: nativeDir, Database: filepath.Join(nativeDir, home.DatabaseName)}
	nativePublication := waitForBuiltinOraclePublication(t, nativeRoot, name)
	read := func(path string) []byte {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	// The Rust launcher closed its DB before returning. In the isolated
	// flavor, use a different file inside the same private socket root.
	if home.DatabaseName != "tmt.db" {
		for _, suffix := range []string{"", "-wal"} {
			source := filepath.Join(nativeDir, "tmt.db"+suffix)
			if _, err := os.Stat(source); os.IsNotExist(err) && suffix != "" {
				continue
			}
			if err := os.WriteFile(nativeRoot.Database+suffix, read(source), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	records, err := storage.ReadWorkspaceBuiltin(t.Context(), nativeRoot)
	if err != nil || len(records) != 1 {
		t.Fatalf("read native private DB: %v (%v)", records, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	observed, err := observeBuiltinCapture(ctx, nativeRoot, records)
	if err != nil || len(observed.Members) != 1 {
		t.Fatalf("Go did not observe the live native member: %+v (%v)", observed, err)
	}
	// Align only wall time. Identity, binding, cwd and all other member data
	// came independently from the read-only Go storage and PTY observers.
	observed.CapturedAtMs = nativePublication.document.snapshot.CapturedAtMs
	root := home.Root{Dir: goDir, Config: filepath.Join(goDir, "config.json")}
	// Observation is complete. Compare the actual locked publication bytes
	// independently of the production event's host-acquisition deadline.
	if err := ensureWorkspaceStore(root, builtinStoreKey); err != nil {
		t.Fatal(err)
	}
	publisher, err := openPublicationKey(root, builtinStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	published, err := publisher.commitBuiltin(observed, nil, nil, nil)
	publisher.close()
	if err != nil || !published {
		t.Fatalf("Go built-in publication: %v (%v)", published, err)
	}
	assertBuiltinOraclePublication(t, root, nativePublication)
}

type builtinOraclePublication struct {
	document   BuiltinDocument
	catalogue  []byte
	generation []byte
}

func assertBuiltinOraclePublication(t *testing.T, root home.Root, want builtinOraclePublication) {
	t.Helper()
	store, err := openStoreKey(root, builtinStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, file := range []struct {
		name  string
		bytes []byte
	}{
		{"latest.json", want.document.bytes},
		{"generations.json", want.catalogue},
		{"auto-" + want.document.entry.Digest + ".json", want.generation},
	} {
		got, err := readPrivateDocument(store, file.name, errSnapshot)
		if err != nil {
			t.Fatalf("read Go %s: %v", file.name, err)
		}
		if !bytes.Equal(file.bytes, got) {
			t.Fatalf("%s differs\nReference: %s\nGo: %s", file.name, file.bytes, got)
		}
	}
}

func TestBuiltinOraclePublicationPinsAcceptedGeneration(t *testing.T) {
	referenceDir, resultDir := t.TempDir(), t.TempDir()
	reference := home.Root{Dir: referenceDir, Config: filepath.Join(referenceDir, "config.json")}
	result := home.Root{Dir: resultDir, Config: filepath.Join(resultDir, "config.json")}
	const name = "CodecWorker"
	first := BuiltinSnapshot{CapturedAtMs: 17, Members: []BuiltinMember{
		{Identity: SnapshotIdentity{ID: "saved-id", Name: name, Lifetime: "saved", Binding: "binding-id"}},
	}}
	publish := func(root home.Root, snapshot BuiltinSnapshot) {
		t.Helper()
		ok, err := publishBuiltinEvent(t.Context(), root, func(context.Context) (BuiltinSnapshot, error) { return snapshot, nil })
		if err != nil || !ok {
			t.Fatalf("publish snapshot at %d: %t (%v)", snapshot.CapturedAtMs, ok, err)
		}
	}
	publish(reference, first)
	accepted, ready, err := readBuiltinOraclePublication(reference, name)
	if err != nil || !ready {
		t.Fatalf("accept member-bearing publication: ready=%t error=%v", ready, err)
	}
	publish(reference, BuiltinSnapshot{CapturedAtMs: 18})
	store, err := openStoreKey(reference, builtinStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	latest, err := readBuiltinDocument(store, "latest.json")
	if err != nil || latest.snapshot.CapturedAtMs != 18 || len(latest.snapshot.Members) != 0 {
		t.Fatalf("later latest snapshot = %+v (%v)", latest.snapshot, err)
	}
	catalogue, err := readPrivateDocument(store, "generations.json", errCatalogue)
	if err != nil || bytes.Equal(catalogue, accepted.catalogue) {
		t.Fatalf("later catalogue did not advance: %s (%v)", catalogue, err)
	}
	publish(result, first)
	assertBuiltinOraclePublication(t, result, accepted)
}

// Native launch readiness can precede capture. Pin the bytes of the accepted
// generation while waiting so a later publication cannot replace the oracle.
func waitForBuiltinOraclePublication(t *testing.T, root home.Root, name string) builtinOraclePublication {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		doc, ready, err := readBuiltinOraclePublication(root, name)
		if err != nil {
			t.Fatalf("read native publication: %v", err)
		}
		if ready {
			return doc
		}
		select {
		case <-ctx.Done():
			t.Fatalf("native latest did not commit the running member %q: %v", name, ctx.Err())
		case <-ticker.C:
		}
	}
}

func readBuiltinOraclePublication(root home.Root, name string) (builtinOraclePublication, bool, error) {
	store, err := openStoreKey(root, builtinStoreKey)
	if err != nil {
		return builtinOraclePublication{}, false, absentOraclePublication(err)
	}
	defer store.Close()
	doc, err := readBuiltinDocument(store, "latest.json")
	if err != nil {
		return builtinOraclePublication{}, false, absentOraclePublication(err)
	}
	if len(doc.snapshot.Members) == 0 {
		return builtinOraclePublication{}, false, nil
	}
	if len(doc.snapshot.Members) != 1 || doc.snapshot.Members[0].Identity.Name != name {
		return builtinOraclePublication{}, false, errors.New("native latest contains unexpected members")
	}
	index, err := readPrivateDocument(store, "generations.json", errCatalogue)
	if err != nil {
		return builtinOraclePublication{}, false, absentOraclePublication(err)
	}
	catalogue, err := decodeCatalogue(index)
	if err != nil {
		return builtinOraclePublication{}, false, err
	}
	latest := catalogue.Entries[len(catalogue.Entries)-1]
	if latest.ID != "g:"+doc.entry.Digest {
		return builtinOraclePublication{}, false, nil
	}
	retained, err := readBuiltinSelection(store, "auto-"+doc.entry.Digest+".json", catalogue, &latest)
	if err != nil {
		return builtinOraclePublication{}, false, absentOraclePublication(err)
	}
	if !bytes.Equal(doc.bytes, retained.bytes) {
		return builtinOraclePublication{}, false, errors.New("native latest differs from its committed generation")
	}
	return builtinOraclePublication{document: doc, catalogue: index, generation: retained.bytes}, true, nil
}

func absentOraclePublication(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// The test creates one native supervisor in a dedicated directory. Close that
// exact private peer and wait for its socket and lock to disappear.
func closeBuiltinOracleFixture(dir string) error {
	sockets, err := filepath.Glob(filepath.Join(dir, "*.sock"))
	if err != nil || len(sockets) == 0 {
		return err
	}
	if len(sockets) != 1 {
		return errors.New("unexpected private oracle socket inventory")
	}
	return closeBuiltinOracleSocket(sockets[0])
}

func closeBuiltinOracleSocket(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 || !privateOwned(info) {
		return errors.New("oracle socket is not private")
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("oracle connection is not a Unix peer")
	}
	uid, _, err := sys.UnixPeer(unix)
	if err != nil || int(uid) != os.Geteuid() {
		return errors.New("oracle peer owner mismatch")
	}
	deadline := time.Now().Add(3 * time.Second)
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	hello := ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientHello, Version: ptyprotocol.Version}
	if _, err := conn.Write(hello.Encode()); err != nil {
		return err
	}
	welcome, err := readBuiltinOracleFrame(conn)
	if err != nil {
		return err
	}
	if welcome.Tag != ptyprotocol.ServerWelcome || welcome.Version != ptyprotocol.Version {
		return errors.New("oracle peer did not welcome the connection")
	}
	closeMember := ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl,
		Control: &ptyprotocol.Control{Tag: ptyprotocol.ControlClose}}
	if _, err := conn.Write(closeMember.Encode()); err != nil {
		return err
	}
	for {
		message, err := readBuiltinOracleFrame(conn)
		if err != nil {
			return err
		}
		if message.Control != nil {
			if message.Control.Tag != ptyprotocol.ReplyApplied || !message.Control.Applied {
				return errors.New("private oracle supervisor refused close")
			}
			break
		}
	}
	lock := strings.TrimSuffix(path, ".sock") + ".lock"
	for {
		_, socketErr := os.Lstat(path)
		_, lockErr := os.Lstat(lock)
		if os.IsNotExist(socketErr) && os.IsNotExist(lockErr) {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("private oracle supervisor kept its socket or lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readBuiltinOracleFrame(r io.Reader) (ptyprotocol.ServerMessage, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return ptyprotocol.ServerMessage{}, err
	}
	size := binary.BigEndian.Uint32(header[1:])
	if size > ptyprotocol.MaxPayload {
		return ptyprotocol.ServerMessage{}, errors.New("oversized oracle frame")
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(r, payload); err != nil {
		return ptyprotocol.ServerMessage{}, err
	}
	return ptyprotocol.ReadServerMessage(header[0], payload)
}
