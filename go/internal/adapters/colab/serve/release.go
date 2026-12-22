package serve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

type candidate struct {
	program, version, digest string
}
type release struct {
	directory, version string
	json               bool
	mu                 sync.Mutex
	installed, failed  string
	next               *candidate
	// The failed release is checked again at retryAt, so a fault that passes
	// (a busy machine, Core in the middle of an upgrade) does not strand the serve.
	retryAt time.Time
	wait    time.Duration
	warn    io.Writer
}

// A failed release is checked again after firstRecheck, then each time twice
// as late, up to lastRecheck.
const (
	firstRecheck = 5 * time.Second
	lastRecheck  = 5 * time.Minute
)

var versionPattern = regexp.MustCompile(`^[a-zA-Z0-9.+-]{1,64}$`)
var (
	invalidRelease = errors.New("invalid installed Colab release")
	// heldRelease names a failed release that is not due for its next check.
	heldRelease = errors.New("the failed Colab release is not due for a check")
)

// TrackRelease watches only the install layout. Neither a development
// executable nor a relocated copy selects programs from a user's PATH.
func (s *Server) TrackRelease(exe, version string, jsonOutput bool, warn io.Writer) {
	s.releaseInfo.version = version
	s.releaseInfo.warn = warn
	s.releaseInfo.json = jsonOutput
	path, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return
	}
	parent := filepath.Dir(path)
	releases := filepath.Dir(parent)
	if filepath.Base(path) == "tmt-colab" && filepath.Base(releases) == "releases" && filepath.Base(filepath.Dir(releases)) == "tmt-colab" {
		s.releaseInfo.directory = parent
	}
}
func (r *release) status() object {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := object{"running": r.version}
	if r.installed != "" {
		out["installed"] = r.installed
		if r.installed == r.failed {
			out["restartFailed"] = true
		}
	}
	return out
}
func (r *release) current() (string, error) {
	return filepath.EvalSymlinks(filepath.Join(filepath.Dir(filepath.Dir(r.directory)), "current"))
}
func owned(dir *os.File, name string, max int64) (*os.File, error) {
	file, err := sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !sys.FileOwnedByEffectiveUser(info) || info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky|0022) != 0 || info.Size() == 0 || info.Size() > max || name == "tmt-colab" && info.Mode().Perm()&0111 == 0 {
		file.Close()
		return nil, invalidRelease
	}
	return file, nil
}
func (r *release) selected(ctx context.Context) (*candidate, error) {
	active, err := r.current()
	if err != nil || active == r.directory {
		return nil, err
	}
	if filepath.Dir(active) != filepath.Dir(r.directory) {
		return nil, invalidRelease
	}
	dir, err := os.Open(active)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	receipt, err := owned(dir, "receipt.json", 64<<10)
	if err != nil {
		return nil, err
	}
	defer receipt.Close()
	raw, err := io.ReadAll(io.LimitReader(receipt, (64<<10)+1))
	var value struct {
		Version string            `json:"version"`
		Hashes  map[string]string `json:"file_sha256"`
	}
	if err != nil || len(raw) > 64<<10 || json.Unmarshal(raw, &value) != nil || !versionPattern.MatchString(value.Version) {
		return nil, invalidRelease
	}
	if value.Version == r.version {
		return nil, nil
	}
	c := &candidate{filepath.Join(active, "tmt-colab"), value.Version, value.Hashes["tmt-colab"]}
	// Keep reporting a failed release, but do not rehash its executable on
	// every watcher tick.
	r.mu.Lock()
	held := r.failed == c.version && time.Now().Before(r.retryAt)
	r.mu.Unlock()
	if held {
		return c, heldRelease
	}
	if len(c.digest) != 64 {
		return c, invalidRelease
	}
	file, err := owned(dir, "tmt-colab", 512<<20)
	if err != nil {
		return c, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return c, err
	}
	deadline := time.Now().Add(10 * time.Second)
	h := sha256.New()
	var total int64
	buf := make([]byte, 64<<10)
	for {
		n, readErr := file.Read(buf)
		total += int64(n)
		if total > info.Size() || ctx.Err() != nil || time.Now().After(deadline) {
			return c, invalidRelease
		}
		h.Write(buf[:n])
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return c, readErr
		}
	}
	if total != info.Size() || hex.EncodeToString(h.Sum(nil)) != c.digest {
		return c, invalidRelease
	}
	if now, e := r.current(); e != nil || now != active {
		return c, invalidRelease
	}
	return c, nil
}

func (r *release) check(ctx context.Context, space string) bool {
	c, err := r.selected(ctx)
	r.mu.Lock()
	if c == nil {
		r.installed = ""
		r.mu.Unlock()
		return false
	}
	r.installed = c.version
	r.mu.Unlock()
	if errors.Is(err, heldRelease) {
		return false
	}
	if err == nil {
		out, failure := invoke.Run(invoke.Request{Program: c.program, Args: []string{"serve", "--upgrade-check", "--inherit-serve-lock", "--json", "--no-open"}, Deadline: time.Now().Add(30 * time.Second), MaxStreamBytes: 16384}, func() bool { return ctx.Err() != nil })
		var ready struct {
			State   string  `json:"state"`
			Version string  `json:"version"`
			Space   string  `json:"spaceId"`
			Schema  *uint64 `json:"schema"`
		}
		if failure == nil && out.Status.Success() && strict(out.Stdout, &ready) == nil && ready.State == "prepared" && ready.Version == c.version && ready.Space == space && ready.Schema != nil {
			if again, e := r.selected(ctx); e == nil && again != nil && *again == *c && ctx.Err() == nil {
				r.mu.Lock()
				r.next, r.failed = c, ""
				r.mu.Unlock()
				return true
			}
		}
	}
	// A check cut off by this serve's own shutdown says nothing of the release.
	if ctx.Err() != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failed == c.version {
		r.wait = min(2*r.wait, lastRecheck)
	} else {
		r.failed, r.wait = c.version, firstRecheck
		if r.warn != nil {
			fmt.Fprintf(r.warn, "Colab %s is still running: installed release %s did not pass its check. Run tmt colab stop, then tmt colab serve --background.\n", r.version, c.version)
		}
	}
	r.retryAt = time.Now().Add(r.wait)
	return false
}

// The watcher owns one timer. Cancellation joins the last verification
// before closing the old store or deciding whether to replace the process.
func (s *Server) watchRelease(parent context.Context) func() {
	r := &s.releaseInfo
	if r.directory == "" {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	time.AfterFunc(0, func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			if r.check(ctx, s.Space()) {
				s.stop(true)
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	})
	return func() { cancel(); <-done }
}

func (s *Server) replace(ctx context.Context) error {
	r := &s.releaseInfo
	if ctx.Err() != nil || r.next == nil || !s.replacing {
		return nil
	}
	current, err := r.selected(ctx)
	if err != nil || current == nil || *current != *r.next {
		return invalidRelease
	}
	args := []string{current.program, "serve", "--foreground", "--no-open", "--inherit-serve-lock"}
	if r.json {
		args = append(args, "--json")
	}
	return sys.ExecWithInput(current.program, args, append(os.Environ(), "TMT_COLAB_REPLACEMENT=1"), s.lock)
}
