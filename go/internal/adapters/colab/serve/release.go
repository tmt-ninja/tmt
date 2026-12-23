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
	warnings           io.Writer
	mu                 sync.Mutex
	installed, failed  string
	retryAt            time.Time
	pause              time.Duration
	next               *candidate
}

// A failed check says little about the release: Core can be busy or changing
// during the same upgrade. It is tried again, less and less often.
const (
	releaseTick     = 5 * time.Second
	releaseMaxPause = 5 * time.Minute
)

// releaseNotice is what a person reads when the serve could not move by itself.
func releaseNotice(running, installed string) string {
	return "Colab " + installed + " is installed, but " + running + " is still running: the new release did not pass its checks. Run tmt colab stop, then tmt colab serve --background."
}

var versionPattern = regexp.MustCompile(`^[a-zA-Z0-9.+-]{1,64}$`)
var invalidRelease = errors.New("invalid installed Colab release")
var errReleasePaused = errors.New("the installed Colab release is checked again later")

// TrackRelease watches only the install layout. Neither a development
// executable nor a relocated copy selects programs from a user's PATH.
func (s *Server) TrackRelease(exe, version string, jsonOutput bool, warnings io.Writer) {
	s.releaseInfo.version = version
	s.releaseInfo.warnings = warnings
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

// FailedRelease is the notice of a running serve that could not move to the
// installed release, or "". A serve that cannot tell is not a failure.
func FailedRelease(ctx context.Context, root string) string {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	code, raw, err := Post(ctx, root, releasePath, nil)
	var status struct {
		Running, Installed string
		RestartFailed      bool
	}
	if err != nil || code != 200 || json.Unmarshal(raw, &status) != nil || !status.RestartFailed {
		return ""
	}
	return releaseNotice(status.Running, status.Installed)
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

// core is the tmt that the selected release calls back. A serve can outlive
// the executable that started it; then it is the tmt of the same installation.
func (r *release) core() string {
	started := invoke.Getenv("TMT_EXECUTABLE")
	installed := filepath.Join(r.directory, "..", "..", "..", "..", "bin", "tmt")
	if !invoke.IsExecutable(started) && invoke.IsExecutable(installed) {
		return installed
	}
	return started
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
	// Keep reporting a failed preflight, but do not rehash the executable and
	// run it on every watcher tick.
	r.mu.Lock()
	paused := r.failed == c.version && time.Now().Before(r.retryAt)
	r.mu.Unlock()
	if paused {
		return c, errReleasePaused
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
	if err == errReleasePaused {
		return false
	}
	if err == nil {
		out, failure := invoke.Run(invoke.Request{Program: c.program, Args: []string{"serve", "--upgrade-check", "--inherit-serve-lock", "--json", "--no-open"}, Deadline: time.Now().Add(30 * time.Second), MaxStreamBytes: 16384,
			Launch: invoke.LaunchOptions{Environment: invoke.Environment{Kind: invoke.InheritWith, Values: [][2]string{{"TMT_EXECUTABLE", r.core()}}}}}, func() bool { return ctx.Err() != nil })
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
	if ctx.Err() != nil {
		return false
	}
	r.mu.Lock()
	first := r.failed != c.version
	if first {
		r.failed, r.pause = c.version, 0
	}
	r.pause = min(max(2*r.pause, releaseTick), releaseMaxPause)
	r.retryAt = time.Now().Add(r.pause)
	r.mu.Unlock()
	if first {
		_, _ = fmt.Fprintln(r.warnings, releaseNotice(r.version, c.version))
	}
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
		ticker := time.NewTicker(releaseTick)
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
	if s.isHub() {
		args = append(args, "--hub")
	}
	return sys.ExecWithInput(current.program, args, invoke.OverlayEnv(os.Environ(), []string{"TMT_EXECUTABLE=" + r.core(), "TMT_COLAB_REPLACEMENT=1"}), s.lock)
}
