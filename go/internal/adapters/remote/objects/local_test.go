package objects

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, got, expected any) {
	t.Helper()
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("got %v, want %v", got, expected)
	}
}

func refusal(t *testing.T, err, expected error) {
	t.Helper()
	if !errors.Is(err, expected) {
		t.Fatalf("got %v, want %v", err, expected)
	}
}

func data(n int, seed byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i)*31 + seed
	}
	return b
}

func id(b byte) ID { return ID(bytes.Repeat([]byte{b}, 32)) }

func spec(i, n, k byte, b []byte) Spec {
	return Spec{id(i), Key{id(n), id(k)}, sha256.Sum256(b), int64(len(b)), bytes.Repeat([]byte{i}, 16)}
}

type fixture struct {
	t              *testing.T
	ctx            context.Context
	root, db, tree string
	store          *remotestore.Store
	local          *Local
	Handle
	q   Quotas
	now int64
}

func fresh(t *testing.T) *fixture {
	root := t.TempDir()
	s, err := remotestore.OpenServing(t.Context(), root)
	check(t, err)
	t.Cleanup(func() { check(t, s.Close()) })
	return &fixture{t: t, ctx: t.Context(), root: root, db: filepath.Join(root, "remote", "objects.db"), tree: filepath.Join(root, "alpha", "objects"), store: s, q: ContractQuotas(), now: 1_000_000_000}
}

func setup(t *testing.T) *fixture { f := fresh(t); check(t, f.open()); return f }

func (f *fixture) clock() int64 { return f.now }

func (f *fixture) open() error {
	l, err := Open(f.ctx, f.store, f.q, f.clock)
	if err != nil {
		return err
	}
	f.local = l
	f.Handle, err = l.Handle("alpha")
	return err
}

func (f *fixture) close() { f.t.Helper(); check(f.t, f.local.Close()) }

func (f *fixture) final(s Spec) string {
	return filepath.Join(f.tree, "blobs", fmt.Sprintf("%x", s.Key.Namespace), fmt.Sprintf("%x", s.Key.Object))
}

func (f *fixture) stage(s Spec) string {
	return filepath.Join(f.tree, "staging", fmt.Sprintf("%x", s.Intent))
}

func (f *fixture) usage() Usage { u, err := f.Usage(f.ctx, nil); check(f.t, err); return u }

func (f *fixture) upload(s Spec, b []byte) {
	f.t.Helper()
	begin, err := f.Begin(f.ctx, s)
	check(f.t, err)
	want(f.t, begin.State, Pending)
	for off := 0; off < len(b); off += 32768 {
		end := min(off+32768, len(b))
		p, err := f.Append(f.ctx, s.Intent, uint32(off/32768), b[off:end])
		check(f.t, err)
		want(f.t, p, Progress{s.Intent, uint32(off/32768 + 1), int64(end)})
	}
	receipt, err := f.Commit(f.ctx, s.Intent)
	check(f.t, err)
	want(f.t, receipt, s)
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	check(t, err)
	return b
}

func absent(t *testing.T, path string) {
	t.Helper()
	_, err := os.Lstat(path)
	refusal(t, err, os.ErrNotExist)
}

func metadata(t *testing.T, path string) sys.FileFingerprint {
	t.Helper()
	m, err := sys.FingerprintPath(path)
	check(t, err)
	return m
}

func links(t *testing.T, path string) uint64 {
	f, err := os.Open(path)
	check(t, err)
	defer f.Close()
	n, _, err := sys.FileAllocation(f)
	check(t, err)
	return n
}

func snapshot(t *testing.T, root string) map[string]string {
	out := map[string]string{}
	check(t, filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[path] = info.Mode().String()
		if info.Mode().IsRegular() {
			out[path] += fmt.Sprintf("%x", sha256.Sum256(read(t, path)))
		}
		return nil
	}))
	return out
}

// Frozen from tmt-remote tests/objects/local.rs::ledger_fixture at
// 90503e4742. After LocalFs drops, copy root.ledger() (gzip -n, base64)
// and final_path(&root,"alpha",1,1) (base64), before Root cleanup.
const rustLedger = `
H4sIAAAAAAAAA+2av2/bRhTHSUs25QRFvKQcOPTcAJUI0I0t10XS1IEl62ITUSVHpuokQCCcpYvERCJVknHsAB3YDB0zpUPR
rXOLDkGHLkXXLAX6B/QP6Naie3siKVKkTcXpj6AF3gckzON937337t7RJuHdG1XdoeiuaQ2Ig1a5BY7nuQ2EOI6bY+csFyGw
MzvR5oNzGnPc20+fvzYyFp5x5+bOymc+nP8193vuNmsCAAAAAPASuBcEQVpdzLkfO5be7VLLIANqD0mb2i2LOkQ3aCe6tdnA
JQ0jraFubeEGOkGLyvhavYFRBVcxU9ZrEyLWt6XW0C7r2tRQo6Tu4kKpXG9oSj40D9XoLjXaNC9fQbhWccU5QVqScu5HQZS6
4VDDidwG7UR8SdXx4ALFaSIzmWfdIP3AZhzZo1lBuijlHq8lItMHgwcO2e/T6aGFsnFszZ3KSFe/hughk9i6aSi+WAnnRjH3
79G2owzJUd8knZbdI8W1d8Pm/pFDbWVfN9i0dBXSMYcO7bQGtkIPh7rFFmtgny73KLiTk29nBfGixLvzzBU9HKcUhhncmA1S
V2sVfBMdU02EUohSDrtldycjiEsS/wmNeenrB7R1nx4F7WzgpFlTbzSTvsbaF7gKplVGe9uYrcSwR2zKRkKFvO0Qln43r+Tb
5mCgO06sQTvsuqPbbWJ1/A5vov1Liw7MA//ygXHfMB8aefnT2zOCKEn8k7OTFRL8yIwrpVSu4uPhIg3f1FCtzs5mtaoEAlSu
1svhXbS5jTevF/rU6Dq9gq+Q11eLcpTrNINo7j0bf1amGQTz5qnjNTnNKq6MW3slzOZew6PNkrCPi8pY28O4hpZRqVZBK8W1
S8XLK2yooP6nRRBI5PfXi8vvXJIntkqa60hxdX1ZntxQKQaR4up6ZMwS9Yortpbj7P6tsgvFnqEfmDcE7dPRYDIrD1ZmLW+b
peUTKbwJsCjb5gfs6ZgiD/vjqxRbwWjV2z1iddMHS8j8FTAc66jVo/1Uq5gCFZaVFZboaGbTHYW9Y/lOQ/2g1LiFruNbheRj
WWbPC1XbrjfZw7O+p1bch7wgLi7yjy97mzv69RddzcS2eHQ/fZf/lX3LsnBOLjG/xysxc0iNeLl4l345nJx25CaR+Rn29wR/
7ieOHQAAAAAAAAAAAAAA/G9YyorV86Q/7BH+BYy+I/jv/xWOHQAAAAAAAAAAAAAApOO67y2IVQavZLNvzPMz87lTvX7/Xb47
fP37J/yPv5RKGz/f+frNC99kyJefiY++eLbwB/mNO/9VJmlw5fPn3MYPb3Hh/6JkFjj//f8pxw4AAAAAAAAAAAAAAF4l92ZH
3xNeyUcE//3/W44dAAAAAAAAAAAAAAD8p1Cz4j/0feBPF6IMHgBQAAA=
`

func TestRustWrittenReopen(t *testing.T) {
	f := fresh(t)
	z, err := gzip.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(rustLedger)))
	check(t, err)
	ledger, err := io.ReadAll(z)
	check(t, err)
	check(t, z.Close())
	body, err := base64.StdEncoding.DecodeString("YWJj")
	check(t, err)
	want(t, string(body), "abc")
	s := spec(1, 1, 1, body)
	check(t, os.WriteFile(f.db, ledger, 0600))
	check(t, os.MkdirAll(filepath.Dir(f.final(s)), 0700))
	check(t, os.MkdirAll(filepath.Dir(f.stage(s)), 0700))
	check(t, os.WriteFile(f.final(s), body, 0600))
	check(t, f.open())
	tr, err := f.Status(f.ctx, s.Intent)
	check(t, err)
	want(t, tr, Transfer{State: Committed, Original: s, AdoptedMS: f.now, ExpiresMS: f.now + 86400000})
	p, err := f.Read(f.ctx, s.Key, 0, 3)
	check(t, err)
	want(t, p, ReadPart{0, 3, body})
	want(t, f.usage(), Usage{37376, 1, 0, 1})
}

func TestPrivateTree(t *testing.T) {
	f := setup(t)
	b := data(32777, 1)
	s := spec(1, 2, 3, b)
	ext := filepath.Dir(f.tree)
	absent(t, ext)
	_, err := f.Begin(f.ctx, s)
	check(t, err)
	absent(t, ext)
	f.upload(s, b)
	key := f.final(s)
	want(t, read(t, key), b)
	file := metadata(t, key)
	want(t, file.Mode&0170777, uint32(0100600))
	want(t, links(t, key), uint64(1))
	absent(t, f.stage(s))
	for _, d := range []string{ext, f.tree, filepath.Dir(f.stage(s)), filepath.Join(f.tree, "blobs"), filepath.Dir(key)} {
		m := metadata(t, d)
		want(t, m.Mode&0170777, uint32(040700))
		want(t, m.UID, file.UID)
	}
	want(t, metadata(t, f.db).Mode&0777, uint32(0600))
	absent(t, filepath.Join(f.root, "beta"))
	matches, err := filepath.Glob(f.db + "-*")
	check(t, err)
	want(t, len(matches), 0)
}

func TestObservationNeverWrites(t *testing.T) {
	f := setup(t)
	b := data(32769, 2)
	done, stale := spec(1, 1, 1, b), spec(2, 1, 2, b)
	f.upload(done, b)
	_, err := f.Begin(f.ctx, stale)
	check(t, err)
	_, err = f.Append(f.ctx, stale.Intent, 0, b[:32768])
	check(t, err)
	f.now += 2 * 86400000
	before := snapshot(t, f.root)
	for i, state := range map[byte]State{1: Committed, 2: Expired, 9: NotObserved} {
		tr, err := f.Status(f.ctx, id(i))
		check(t, err)
		want(t, tr.State, state)
	}
	r, err := f.Stat(f.ctx, done.Key)
	check(t, err)
	want(t, r, done)
	want(t, f.usage().ActiveUploads, uint32(1))
	want(t, snapshot(t, f.root), before)
}

func TestLease(t *testing.T) {
	f := setup(t)
	_, err := Open(f.ctx, f.store, f.q, f.clock)
	refusal(t, err, ErrUnavailable)
	_, err = remotestore.OpenServing(f.ctx, f.root)
	if err == nil || !strings.Contains(err.Error(), "already serving") {
		t.Fatal(err)
	}
	_, err = Open(f.ctx, nil, f.q, f.clock)
	refusal(t, err, ErrUnavailable)
	old := f.Handle
	f.close()
	check(t, f.open())
	_, err = old.Usage(f.ctx, nil)
	refusal(t, err, ErrUnavailable)
	check(t, f.store.Close())
	_, err = f.Begin(f.ctx, spec(1, 1, 1, nil))
	refusal(t, err, ErrUnavailable)
	_, err = Open(f.ctx, f.store, f.q, f.clock)
	refusal(t, err, ErrUnavailable)

	replaced := fresh(t)
	dir := filepath.Dir(replaced.db)
	check(t, os.Rename(dir, dir+".old"))
	check(t, os.Mkdir(dir, 0700))
	check(t, os.WriteFile(filepath.Join(dir, "serve.lock"), nil, 0600))
	refusal(t, replaced.open(), remotestore.ErrUnsafeObjects)
	absent(t, replaced.db)
}

func TestMaximum(t *testing.T) {
	f := setup(t)
	over := spec(1, 1, 1, []byte("x"))
	over.Length = 12<<20 + 1
	wide := spec(2, 1, 2, []byte("x"))
	wide.Binding = make([]byte, 2049)
	for _, s := range []Spec{over, wide} {
		_, err := f.Begin(f.ctx, s)
		refusal(t, err, ErrInvalid)
	}
	want(t, f.usage(), Usage{})
	b := data(12<<20, 6)
	s := spec(3, 1, 3, b)
	f.upload(s, b)
	p, err := f.Read(f.ctx, s.Key, s.Length-5, 100)
	check(t, err)
	want(t, p.Bytes, b[len(b)-5:])
	tr, err := f.Begin(f.ctx, s)
	check(t, err)
	want(t, tr.State, Committed)
	want(t, tr.Original, s)
}

func TestConstantsAndNames(t *testing.T) {
	want(t, []int{block, record, fence, ledgerBase, treeBase, ChunkBytes, MaxPayloadBytes, MaxBindingBytes, stagingMS}, []int{4096, 8192, 4608, 262144, 20480, 32768, 12582912, 2048, 86400000})
	f := setup(t)
	for _, bad := range []string{"", "remote", "Alpha", "a/b", "..", "a b", strings.Repeat("x", 33), "9lives"} {
		_, err := f.local.Handle(bad)
		refusal(t, err, ErrInvalid)
	}
	_, err := f.local.Handle("colab")
	check(t, err)
}

func TestContractQuotas(t *testing.T) {
	want(t, ContractQuotas(), Quotas{67108864, 536870912, 1073741824, 1024, 8192, 32768, 32, 16384, 65536})
}

func TestSpentBudget(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	late, stop := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer stop()
	for _, ctx := range []context.Context{cancelled, late} {
		f := fresh(t)
		_, err := Open(ctx, f.store, f.q, f.clock)
		refusal(t, err, ctx.Err())
		absent(t, f.db)
		check(t, f.open())
		f.close()
		before := snapshot(t, f.root)
		_, err = Open(ctx, f.store, f.q, f.clock)
		refusal(t, err, ctx.Err())
		check(t, f.open())
		refusal(t, f.local.Reconcile(ctx), ctx.Err())
		want(t, snapshot(t, f.root), before)
	}
}
