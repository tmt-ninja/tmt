package pi

import (
	"encoding/json/v2"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// callerSessionEntries is native session_presence PRESENCE_ENTRIES: the
// directory entries one exact-file search may visit.
const callerSessionEntries = 16_384

// CallerSessionMarker is native drivers/pi/caller_session.rs coordinates:
// PI_SESSION_ID, which may never name a path.
func CallerSessionMarker(lookup func(string) (string, bool)) core.CallerSessionMarker {
	session, present := lookup("PI_SESSION_ID")
	var coordinates *core.CallerSession
	if present && !strings.ContainsAny(session, `/\`) && session != "." && session != ".." &&
		core.ValidProviderSessionID(session) {
		coordinates = &core.CallerSession{Session: session}
	}
	return core.ClassifyCallerSession(present, coordinates)
}

// AgentDirectory is native drivers/pi.rs agent_dir.
func AgentDirectory(env runtime.ProviderEnvironment) string {
	configured, ok := env.Var("PI_CODING_AGENT_DIR")
	switch {
	case !ok:
		return filepath.Join(env.Home, ".pi", "agent")
	case configured == "~":
		return env.Home
	case strings.HasPrefix(configured, "~/"):
		return filepath.Join(env.Home, strings.TrimPrefix(configured, "~/"))
	}
	return env.Resolve(configured)
}

// VerifyCallerSessionHeader is native verify_header: an on-disk session
// header under the agent's sessions directory must name this session. An
// ephemeral --no-session run writes no file and passes; links, duplicates
// and corrupt headers refuse.
func VerifyCallerSessionHeader(session core.CallerSession, env runtime.ProviderEnvironment, deadline time.Time) error {
	root := filepath.Join(AgentDirectory(env), "sessions")
	path, err := findCallerSessionFile(root, session.Session, deadline)
	if err != nil || path == "" {
		return err
	}
	line, ok := runtime.ReadCallerHeader(root, path, deadline)
	if !ok {
		return core.CallerSessionHeaderUnavailable
	}
	var header struct {
		Kind *string `json:"type"`
		ID   *string `json:"id"`
	}
	if json.Unmarshal(line, &header) != nil || header.Kind == nil || header.ID == nil ||
		*header.Kind != "session" || *header.ID != session.Session {
		return core.CallerSessionHeaderShape
	}
	return nil
}

func findCallerSessionFile(root, session string, deadline time.Time) (string, error) {
	unavailable := core.CallerSessionHeaderUnavailable
	if !time.Now().Before(deadline) {
		return "", unavailable
	}
	visited := 0
	list := func(dir string) ([]fs.DirEntry, error) {
		file, err := os.Open(dir)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		entries, err := file.ReadDir(callerSessionEntries + 1 - visited)
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return entries, err
	}
	projects, err := list(root)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", unavailable
	}
	suffix := "_" + session + ".jsonl"
	found := ""
	for _, project := range projects {
		visited++
		if visited > callerSessionEntries || !time.Now().Before(deadline) {
			return "", unavailable
		}
		if !project.IsDir() {
			continue
		}
		files, err := list(filepath.Join(root, project.Name()))
		if err != nil {
			return "", unavailable
		}
		for _, file := range files {
			visited++
			if visited > callerSessionEntries || !time.Now().Before(deadline) {
				return "", unavailable
			}
			if !strings.HasSuffix(file.Name(), suffix) {
				continue
			}
			if !file.Type().IsRegular() || found != "" {
				return "", unavailable
			}
			found = filepath.Join(root, project.Name(), file.Name())
		}
	}
	return found, nil
}
