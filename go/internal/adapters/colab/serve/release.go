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
	installed          string
	next               *candidate
	// failed is the selection whose last check failed. It is checked again at
	// retry: the check needs Core, the store and a fresh process, and any of
	// them can be briefly unavailable while an upgrade runs (#8716).
	failed candidate
	wait   time.Duration
	retry  time.Time
}

const (
	firstRetry = 5 * time.Second
	lastRetry  = 5 * time.Minute
)

var versionPattern = regexp.MustCompile(`^[a-zA-Z0-9.+-]{1,64}$`)
var invalidRelease = errors.New("invalid installed Colab release")

// TrackRelease watches only the install layout. Neither a development
// executable nor a relocated copy selects programs from a user's PATH.
func (s *Server) TrackRelease(exe, version string, jsonOutput bool) {
	s.releaseInfo.version = version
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
		if r.failed != (candidate{}) {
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

// chosen reads which other release the install selects, without its executable.
func (r *release) chosen() (*candidate, error) {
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
	return &candidate{filepath.Join(active, "tmt-colab"), value.Version, value.Hashes["tmt-colab"]}, nil
}

func (r *release) selected(ctx context.Context) (*candidate, error) {
	c, err := r.chosen()
	if err != nil || c == nil {
		return nil, err
	}
	return c, r.verify(ctx, c)
}

// verify matches the executable with its receipt and the selection.
func (r *release) verify(ctx context.Context, c *candidate) error {
	if len(c.digest) != 64 {
		return invalidRelease
	}
	active := filepath.Dir(c.program)
	dir, err := os.Open(active)
	if err != nil {
		return err
	}
	defer dir.Close()
	file, err := owned(dir, "tmt-colab", 512<<20)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	deadline := time.Now().Add(10 * time.Second)
	h := sha256.New()
	var total int64
	buf := make([]byte, 64<<10)
	for {
		n, readErr := file.Read(buf)
		total += int64(n)
		if total > info.Size() || ctx.Err() != nil || time.Now().After(deadline) {
			return invalidRelease
		}
		h.Write(buf[:n])
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if total != info.Size() || hex.EncodeToString(h.Sum(nil)) != c.digest {
		return invalidRelease
	}
	if now, e := r.current(); e != nil || now != active {
		return invalidRelease
	}
	return nil
}

func (r *release) check(ctx context.Context, space string) bool {
	c, _ := r.chosen()
	r.mu.Lock()
	if c == nil {
		r.installed, r.failed = "", candidate{}
		r.mu.Unlock()
		return false
	}
	r.installed = c.version
	again := r.failed == *c
	if !again {
		r.failed = candidate{}
	}
	early := again && time.Now().Before(r.retry)
	r.mu.Unlock()
	if early {
		return false
	}
	if r.verify(ctx, c) == nil {
		out, failure := invoke.Run(invoke.Request{Program: c.program, Args: []string{"serve", "--upgrade-check", "--inherit-serve-lock", "--json", "--no-open"}, Deadline: time.Now().Add(30 * time.Second), MaxStreamBytes: 16384}, func() bool { return ctx.Err() != nil })
		var ready struct {
			State   string  `json:"state"`
			Version string  `json:"version"`
			Space   string  `json:"spaceId"`
			Schema  *uint64 `json:"schema"`
		}
		if failure == nil && out.Status.Success() && strict(out.Stdout, &ready) == nil && ready.State == "prepared" && ready.Version == c.version && ready.Space == space && ready.Schema != nil {
			if now, e := r.selected(ctx); e == nil && now != nil && *now == *c && ctx.Err() == nil {
				r.mu.Lock()
				r.next = c
				r.mu.Unlock()
				return true
			}
		}
	}
	if ctx.Err() != nil {
		return false
	}
	r.mu.Lock()
	if again {
		r.wait = min(2*r.wait, lastRetry)
	} else {
		r.wait = firstRetry
	}
	r.failed, r.retry = *c, time.Now().Add(r.wait)
	r.mu.Unlock()
	if !again {
		fmt.Fprintln(os.Stderr, staleServe(r.version, c.version))
	}
	return false
}

func staleServe(running, installed string) string {
	return fmt.Sprintf("Colab %s is installed, but %s is still running. Run tmt colab stop, then tmt colab serve --background.", installed, running)
}

// StaleServe asks the running serve whether it failed to move to the installed
// release and returns what its owner has to do, or "". A background serve has
// no terminal of its own, so the commands people run say it.
func StaleServe(ctx context.Context, root string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	code, raw, err := Post(ctx, root, releasePath, nil)
	var status struct {
		Running, Installed string
		RestartFailed      bool
	}
	if err != nil || code != 200 || json.Unmarshal(raw, &status) != nil || !status.RestartFailed {
		return ""
	}
	return staleServe(status.Running, status.Installed)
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
