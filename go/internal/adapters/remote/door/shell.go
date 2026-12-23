package door

import (
	"cmp"
	"context"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
)

type descriptions interface {
	SocketIdentity(string) os.FileInfo
	Describe(context.Context, string) ([]byte, error)
}
type cached struct {
	identity os.FileInfo
	good     *declaration
	at       time.Time
	running  chan struct{}
}
type shell struct {
	origin, base string
	source       descriptions
	now          func() time.Time
	ctx          context.Context
	cancel       context.CancelFunc
	mu           sync.Mutex
	entries      map[string]*cached
	workers      sync.WaitGroup
}

func newShell(origin, base string, source descriptions) *shell {
	ctx, cancel := context.WithCancel(context.Background())
	s := &shell{origin: origin, base: base, source: source, ctx: ctx, cancel: cancel, now: time.Now, entries: map[string]*cached{}}
	for _, reg := range mount.Registrations() {
		s.entries[reg["name"].(string)] = &cached{}
	}
	return s
}
func (s *shell) stop() {
	s.mu.Lock()
	s.cancel()
	s.mu.Unlock()
	s.workers.Wait()
}
func (s *shell) refresh(name string, e *cached, id os.FileInfo) {
	defer s.workers.Done()
	ctx, cancel := context.WithTimeout(s.ctx, time.Second)
	defer cancel()
	data, err := s.source.Describe(ctx, name)
	d, valid := description(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil && valid && ctx.Err() == nil && e.identity != nil && os.SameFile(id, e.identity) && os.SameFile(id, s.source.SocketIdentity(name)) {
		e.good = &d
		e.at = s.now()
	}
	close(e.running)
	e.running = nil
}
func (s *shell) snapshot(parent context.Context) []module {
	valid := s.valid(parent)
	if valid == nil {
		return []module{}
	}
	return compose(s.origin, s.base, valid)
}

// hub reports whether the extension that is there now takes other people.
func (s *shell) hub(ctx context.Context, name string) bool {
	d := s.valid(ctx)[name]
	return d != nil && d.Hub
}

// valid is what each extension last said of itself, or nil after the end.
func (s *shell) valid(parent context.Context) map[string]*declaration {
	ctx, cancel := context.WithTimeout(parent, 300*time.Millisecond)
	defer cancel()
	s.mu.Lock()
	var waits []chan struct{}
	for name, e := range s.entries {
		if s.ctx.Err() != nil {
			break
		}
		id := s.source.SocketIdentity(name)
		if id != nil && !os.SameFile(id, e.identity) {
			e.good = nil
		}
		if id != nil {
			e.identity = id
		}
		if e.running == nil && id != nil && (e.good == nil || s.now().Sub(e.at) >= 5*time.Second) {
			e.running = make(chan struct{})
			s.workers.Add(1)
			go s.refresh(name, e, id)
		}
		if e.running != nil {
			waits = append(waits, e.running)
		}
	}
	s.mu.Unlock()
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
		case <-s.ctx.Done():
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil
	}
	valid := map[string]*declaration{}
	for name, e := range s.entries {
		if e.good != nil && s.now().Sub(e.at) <= 30*time.Second {
			valid[name] = e.good
		}
	}
	return valid
}
func compose(origin, base string, valid map[string]*declaration) []module {
	remote := origin + "/remote/"
	modules := []module{{Extension: "remote", display: display{NeedsYou: new(uint16(0)), navigation: navigation{
		Rail:     rail{"Remote", "monitor-smartphone", remote, new(uint16(200))},
		Menu:     []menuItem{{link: link{"remote", "Remote", remote}}},
		Settings: []link{{"settings", "My Remotes", remote}},
	}}}}
	claims := map[string]int{}
	for _, d := range valid {
		for _, extra := range d.Modules {
			if f := extra.RootAppFamily; f != nil {
				claims[*f]++
			}
		}
	}
	for name, d := range valid {
		root := base + name + "/"
		modules = append(modules, module{display: d.display, Extension: name}.resolve(origin, root))
		for _, extra := range d.Modules {
			m := module{Extension: name, Module: extra.ID, display: display{navigation: extra.navigation}}
			if f := extra.RootAppFamily; f != nil && claims[*f] == 1 {
				m.RootAppFamily = *f
			}
			modules = append(modules, m.resolve(origin, root))
		}
	}
	slices.SortFunc(modules, func(a, b module) int {
		return cmp.Or(cmp.Compare(*a.Rail.Order, *b.Rail.Order), cmp.Compare(a.Extension, b.Extension), cmp.Compare(a.Module, b.Module))
	})
	return modules
}
