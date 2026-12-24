//go:build darwin || linux

package runtime

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// SessionPresence is the evidence available for one remembered UUID.
type SessionPresence uint8

const (
	SessionUnknown SessionPresence = iota
	SessionPresent
	SessionMissing
	SessionUnreadable
)

const (
	sessionPresenceBudget  = 500 * time.Millisecond
	sessionPresenceEntries = 16_384
)

// ProbeSessionPresence checks only file names and metadata in the selected
// provider's tree. The lookup is the environment admitted for the invocation.
func ProbeSessionPresence(ctx context.Context, driver core.DriverName, session string, lookup func(string) (string, bool)) SessionPresence {
	if !validPresenceUUID(session) || lookup == nil {
		return SessionUnknown
	}
	ctx, cancel := context.WithTimeout(ctx, sessionPresenceBudget)
	defer cancel()
	switch driver {
	case core.DriverClaude:
		root := providerPresenceRoot(lookup, "CLAUDE_CONFIG_DIR", ".claude")
		if root == "" {
			return SessionUnknown
		}
		return probeSessionTree(ctx, filepath.Join(root, "projects"), 1, sessionPresenceEntries, func(name string) bool {
			return name == session+".jsonl"
		})
	case core.DriverCodex:
		root := providerPresenceRoot(lookup, "CODEX_HOME", ".codex")
		if root == "" {
			return SessionUnknown
		}
		rollout := func(name string) bool {
			prefix, ok := strings.CutSuffix(name, session+".jsonl")
			return ok && strings.HasPrefix(prefix, "rollout-") && strings.HasSuffix(prefix, "-")
		}
		current := probeSessionTree(ctx, filepath.Join(root, "sessions"), 3, sessionPresenceEntries, rollout)
		if current != SessionMissing {
			return current
		}
		archive := filepath.Join(root, "archived_sessions")
		if _, err := os.Lstat(archive); errors.Is(err, fs.ErrNotExist) {
			return SessionMissing
		} else if err != nil {
			return SessionUnknown
		}
		if probeSessionTree(ctx, archive, 0, sessionPresenceEntries, rollout) == SessionMissing {
			return SessionMissing
		}
	case "agy":
		root := providerPresenceRoot(lookup, "ANTIGRAVITY_APP_DATA_DIR", ".gemini/antigravity-cli")
		if root == "" {
			return SessionUnknown
		}
		return probeExactSession(ctx, filepath.Join(root, "brain"),
			[]string{session, ".system_generated", "logs"}, "transcript.jsonl")
	case "pi":
		root := piPresenceRoot(lookup)
		if root == "" {
			return SessionUnknown
		}
		return probePiSession(ctx, root, session)
	}
	return SessionUnknown
}

// SessionRootVariable names the setting of the folder where a provider keeps
// its conversations, or nothing when it is not one variable.
func SessionRootVariable(driver core.DriverName) string {
	return map[core.DriverName]string{core.DriverClaude: "CLAUDE_CONFIG_DIR", core.DriverCodex: "CODEX_HOME",
		"agy": "ANTIGRAVITY_APP_DATA_DIR"}[driver]
}

// ProcessFolders looks up what decides where the providers of a running process
// keep their conversations, as that process was started. It is nil when that
// cannot be read or the process is not the one meant.
func ProcessFolders(ctx context.Context, observer Observer, process Incarnation) func(string) (string, bool) {
	found, status := sys.ProcessEnvironment(process.PID, func(name string) bool {
		return name == "HOME" || invoke.IsProviderHomeKey(name)
	})
	if status != sys.ArgsRead {
		return nil
	}
	// Read after it, so that the number was not another process there.
	if observed, err := observer.Observe(ctx, process.PID); err != nil || observed.Match(process) != Alive {
		return nil
	}
	return func(name string) (string, bool) { value, set := found[name]; return value, set }
}

// probeExactSession mirrors native session_presence::probe_exact. A
// missing tree is inconclusive. Within a readable tree, only an ENOENT at
// the expected location proves absence. Check the leaf's type before
// opening it, and pin each directory against a possible symlink swap.
func probeExactSession(ctx context.Context, root string, directory []string, name string) SessionPresence {
	if ctx.Err() != nil {
		return SessionUnknown
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		return SessionUnknown
	}
	defer base.Close()
	dir, err := base.Open(".")
	if err != nil {
		return SessionUnknown
	}
	defer func() { dir.Close() }()
	for i, part := range directory {
		if ctx.Err() != nil {
			return SessionUnknown
		}
		info, err := base.Lstat(filepath.Join(directory[:i+1]...))
		if errors.Is(err, fs.ErrNotExist) {
			return SessionMissing
		}
		if err != nil || !info.IsDir() {
			return SessionUnknown
		}
		child, err := sys.OpenEntryNoFollow(dir, part, os.O_RDONLY, 0)
		if err != nil {
			return SessionUnknown
		}
		dir.Close()
		dir = child
		opened, err := dir.Stat()
		if err != nil || !os.SameFile(info, opened) {
			return SessionUnknown
		}
	}
	if ctx.Err() != nil {
		return SessionUnknown
	}
	info, err := base.Lstat(filepath.Join(filepath.Join(directory...), name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return SessionMissing
	case errors.Is(err, fs.ErrPermission):
		return SessionUnreadable
	case err != nil:
		return SessionUnknown
	case !info.Mode().IsRegular():
		return SessionUnreadable
	default:
		presence := openSessionFile(dir, name)
		if ctx.Err() != nil {
			return SessionUnknown
		}
		return presence
	}
}

// piPresenceRoot is native drivers/pi.rs sessions_root over agent_dir:
// PI_CODING_AGENT_DIR with "~" and "~/" taken from HOME, else HOME/.pi/agent.
func piPresenceRoot(lookup func(string) (string, bool)) string {
	home, _ := lookup("HOME")
	configured, _ := lookup("PI_CODING_AGENT_DIR")
	agent := configured
	switch {
	case configured == "":
		if home == "" {
			return ""
		}
		agent = filepath.Join(home, ".pi", "agent")
	case configured == "~":
		agent = home
	case strings.HasPrefix(configured, "~/"):
		if home == "" {
			return ""
		}
		agent = filepath.Join(home, configured[2:])
	}
	if agent == "" {
		return ""
	}
	root, err := filepath.Abs(filepath.Join(agent, "sessions"))
	if err != nil {
		return ""
	}
	return root
}

// probePiSession is native drivers/pi.rs session_presence. find_session_file
// picks the newest regular <project>/*_<session>.jsonl one level below the
// root; no match, or a root it cannot list, is Missing. probe_exact then
// admits that file by name and metadata only.
func probePiSession(ctx context.Context, root, session string) SessionPresence {
	base, err := os.Open(root)
	if err != nil {
		return SessionMissing
	}
	defer base.Close()
	projects, err := base.ReadDir(sessionPresenceEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return SessionMissing
	}
	if len(projects) > sessionPresenceEntries {
		return SessionUnknown
	}
	suffix := "_" + session + ".jsonl"
	var newest time.Time
	var project, name string
	for _, entry := range projects {
		if ctx.Err() != nil {
			return SessionUnknown
		}
		if !entry.IsDir() {
			continue
		}
		dir, err := sys.OpenEntryNoFollow(base, entry.Name(), os.O_RDONLY, 0)
		if err != nil {
			continue
		}
		files, _ := dir.ReadDir(sessionPresenceEntries)
		dir.Close()
		for _, file := range files {
			if !strings.HasSuffix(file.Name(), suffix) || !file.Type().IsRegular() {
				continue
			}
			// Native symlink_metadata on the joined path: a regular file only.
			info, err := os.Lstat(filepath.Join(root, entry.Name(), file.Name()))
			if err == nil && info.Mode().IsRegular() && (name == "" || info.ModTime().After(newest)) {
				newest, project, name = info.ModTime(), entry.Name(), file.Name()
			}
		}
	}
	if name == "" {
		return SessionMissing
	}
	dir, err := sys.OpenEntryNoFollow(base, project, os.O_RDONLY, 0)
	if err != nil {
		return SessionUnknown
	}
	defer dir.Close()
	if _, err := os.Lstat(filepath.Join(root, project, name)); errors.Is(err, fs.ErrNotExist) {
		return SessionMissing
	}
	return openSessionFile(dir, name)
}

func providerPresenceRoot(lookup func(string) (string, bool), key, fallback string) string {
	path, set := lookup(key)
	if !set || path == "" {
		home, set := lookup("HOME")
		if !set || home == "" {
			return ""
		}
		path = filepath.Join(home, fallback)
	}
	root, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	return root
}

// Native's UUID parser also admits simple, braced and URN forms. Match the
// original spelling against the filename, as the native probe does.
func validPresenceUUID(session string) bool {
	switch {
	case len(session) == 38 && session[0] == '{' && session[37] == '}':
		session = session[1:37]
	case len(session) == 45 && strings.HasPrefix(session, "urn:uuid:"):
		session = session[9:]
	case len(session) == 32:
		session = session[:8] + "-" + session[8:12] + "-" + session[12:16] + "-" + session[16:20] + "-" + session[20:]
	}
	return core.ValidUUID(strings.ToLower(session))
}

type sessionTreeProbe struct {
	ctx        context.Context
	remaining  int
	names      func(string) bool
	pending    [][]string
	unreadable bool
	doubt      bool
}

func probeSessionTree(ctx context.Context, root string, depth, entries int, names func(string) bool) SessionPresence {
	if ctx.Err() != nil {
		return SessionUnknown
	}
	base, err := os.OpenRoot(root)
	if err != nil {
		return SessionUnknown
	}
	defer base.Close()
	probe := sessionTreeProbe{ctx: ctx, remaining: entries, names: names, pending: [][]string{nil}}
	for len(probe.pending) > 0 {
		last := len(probe.pending) - 1
		directory := probe.pending[last]
		probe.pending = probe.pending[:last]
		dir, err := openSessionDirectory(base, directory)
		if err != nil {
			return SessionUnknown
		}
		result := probe.visit(dir, directory, depth)
		dir.Close()
		if result != SessionMissing {
			return result
		}
	}
	if probe.unreadable {
		return SessionUnreadable
	}
	if probe.doubt {
		return SessionUnknown
	}
	return SessionMissing
}

// Reopen each directory component without following a possible replacement
// link. The root is already pinned and walking requires neither a path outside
// it nor any transcript bytes.
func openSessionDirectory(base *os.Root, directory []string) (*os.File, error) {
	dir, err := base.Open(".")
	if err != nil {
		return nil, err
	}
	for _, name := range directory {
		child, err := sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0)
		dir.Close()
		if err != nil {
			return nil, err
		}
		info, err := child.Stat()
		if err != nil || !info.IsDir() {
			child.Close()
			return nil, errors.New("provider session directory changed")
		}
		dir = child
	}
	return dir, nil
}

func (p *sessionTreeProbe) visit(dir *os.File, directory []string, depth int) SessionPresence {
	for p.ctx.Err() == nil {
		batch, err := dir.ReadDir(64)
		for _, entry := range batch {
			p.remaining--
			if p.remaining < 0 || p.ctx.Err() != nil {
				return SessionUnknown
			}
			if len(directory) < depth {
				switch {
				case entry.IsDir():
					p.pending = append(p.pending, slices.Concat(directory, []string{entry.Name()}))
				case !entry.Type().IsRegular():
					p.doubt = true
				}
				continue
			}
			if !utf8.ValidString(entry.Name()) || !p.names(entry.Name()) {
				continue
			}
			if !entry.Type().IsRegular() {
				p.unreadable = true
				continue
			}
			switch openSessionFile(dir, entry.Name()) {
			case SessionPresent:
				return SessionPresent
			case SessionUnreadable:
				p.unreadable = true
			default:
				p.doubt = true
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) || p.ctx.Err() != nil {
				return SessionUnknown
			}
			return SessionMissing
		}
	}
	return SessionUnknown
}

func openSessionFile(dir *os.File, name string) SessionPresence {
	file, err := sys.OpenEntryNoFollow(dir, name, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrPermission) {
		return SessionUnreadable
	}
	if err != nil {
		return SessionUnknown
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return SessionUnknown
	}
	return SessionPresent
}
