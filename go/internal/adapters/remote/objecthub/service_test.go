package objecthub

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extobjects/carrier"
)

func TestDisabledAndInvalidDeclarationsLeaveStorageUntouched(t *testing.T) {
	var degraded *Service
	want(t, degraded.Snapshot(), []Status{{"colab", "unavailable", "storage"}})
	idle, err := degraded.WhileIdle(t.Context(), func() { t.Fatal("degraded restart") })
	want(t, idle, false)
	want(t, err, ErrUnavailable)
	root := t.TempDir()
	store, err := remotestore.OpenServing(t.Context(), root)
	check(t, err)
	defer store.Close()
	for _, ds := range [][]declaration{nil, {{"../beta", 1, false}}, {{"remote", 1, false}}, {{"alpha", 1, false}, {"alpha", 1, false}}} {
		s, err := open(t.Context(), store, host, "/base", ds, objects.ContractQuotas(), time.Now().UnixMilli)
		want(t, s == nil, true)
		want(t, errors.Is(err, objects.ErrInvalid), len(ds) > 0)
		_, err = os.Lstat(filepath.Join(root, "remote", "objects.db"))
		want(t, os.IsNotExist(err), true)
	}
}

// Keep the path below the Unix socket limit even on Darwin.
func TestOnlyDeclaredColabActivatesOnAnOwnerOnlySocket(t *testing.T) {
	want(t, localDeclarations(), []declaration{{name: "colab", tunnels: 16, http: true}})
	root, err := os.MkdirTemp("/tmp", "r4-")
	check(t, err)
	t.Cleanup(func() { check(t, os.RemoveAll(root)) })
	store, err := remotestore.OpenServing(t.Context(), root)
	check(t, err)
	defer store.Close()
	s, err := Open(t.Context(), store, host, "/base")
	check(t, err)
	defer s.Close()
	want(t, s.Snapshot(), []Status{{"colab", "unavailable", "setup"}})
	for _, name := range []string{"alpha", "remote", "../colab", "Colab", ""} {
		want(t, s.Ensure(t.Context(), name), false)
		_, err = s.Activate(t.Context(), name)
		want(t, err, ErrUnavailable)
		want(t, s.Pending(name, nil) == nil, true)
	}
	dir := filepath.Join(root, "colab")
	path := filepath.Join(dir, "door.sock")
	check(t, os.Mkdir(dir, 0700))
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	check(t, err)
	defer listener.Close()
	refuse := func() {
		t.Helper()
		_, err := s.Activate(t.Context(), "colab")
		if err == nil {
			t.Fatal("accepted unsafe endpoint")
		}
		want(t, s.Pending("colab", nil) == nil, true)
	}
	check(t, os.Chmod(path, 0660))
	refuse()
	check(t, os.Chmod(path, 0600))
	check(t, os.Chmod(dir, 0750))
	refuse()
	check(t, os.Chmod(dir, 0700))
	for _, entry := range []string{path, dir} {
		saved := entry + ".real"
		check(t, os.Rename(entry, saved))
		check(t, os.Symlink(saved, entry))
		refuse()
		check(t, os.Remove(entry))
		check(t, os.Rename(saved, entry))
	}
	done := make(chan error, 1)
	go func() { _, err := s.Activate(t.Context(), "colab"); done <- err }()
	until := time.Now().Add(3 * time.Second)
	check(t, listener.SetDeadline(until))
	conn, err := listener.AcceptUnix()
	check(t, err)
	link, err := carrier.Accept(conn, carrier.Expect{Host: host, Mount: "/base/x/colab/"}, carrier.ContractBudgets(), until)
	check(t, err)
	bus := carrier.StartBus(link, carrier.ContractBudgets(), carrier.ContractCaps(), nil)
	defer bus.Close()
	check(t, <-done)
	want(t, bus.Supports(wire.MethodMintRead), true)
	want(t, bus.Supports(wire.MethodList), false)
	want(t, s.Snapshot(), []Status{{Extension: "colab", State: "ready"}})
	p := &peer{fixture: &fixture{t: t, Service: s}, bus: bus, name: "colab"}
	before := p.usage()
	r := p.request(wire.ConfigInput{}, func(a *wire.Admit) wire.Decision {
		want(t, a.Context, wire.Context{Kind: wire.ContextLocalExtension})
		return wire.DecisionAllow
	})
	want(t, r.Success.(wire.ConfigResult).Limits.Local, true)
	want(t, p.usage(), before)
	check(t, os.Chmod(path, 0660))
	_, err = s.Activate(t.Context(), "colab")
	want(t, err != nil, true)
	want(t, s.Snapshot()[0].State, "ready")
}

func TestExplicitSetupFallsBackOnceWithoutSchedulingRecovery(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	attempts := 0
	f.connect = func(context.Context, string) (net.Conn, error) { attempts++; return nil, ErrUnavailable }
	_, err := f.Activate(t.Context(), "beta")
	want(t, err != nil, true)
	f.mu.Lock()
	retry := f.find("beta").retry
	f.mu.Unlock()
	want(t, retry.IsZero(), true)
	check(t, f.Close())
	want(t, attempts, 2)
}

func TestInstallationRequestBudgetIsSharedAcrossExtensions(t *testing.T) {
	f := fresh(t, objects.ContractQuotas())
	f.budget = carrier.NewBudget(1, 32)
	a, b := f.pair("alpha"), f.pair("beta")
	a.send(wire.ConfigInput{})
	first := a.next().(*wire.Admit)
	b.send(wire.ConfigInput{})
	_, _, err := b.bus.Recv(time.Now().Add(3 * time.Second))
	want(t, err != nil && b.bus.Fault() != nil, true)
	a.answer(first, wire.DecisionAllow)
	a.answer(a.next().(*wire.Admit), wire.DecisionAllow)
	want(t, a.next().(*wire.ResultFrame).Failure, (*wire.ErrorCode)(nil))
	want(t, f.budget.IsIdle(), true)
}

func TestEightCandidatesBlockANinthInstallationBus(t *testing.T) {
	s := &Service{ctx: t.Context()}
	for i := range 9 {
		d := &slot{declaration: declaration{name: string(rune('a' + i)), tunnels: 1}}
		if i < 8 {
			d.setup = &flight{}
		}
		s.slots = append(s.slots, d)
	}
	_, err := s.Activate(context.Background(), "i")
	want(t, err, ErrCapacity)
	want(t, s.Snapshot()[8].Reason, "capacity")
	s.slots[0].setup = nil
	want(t, s.full(), false)
}
