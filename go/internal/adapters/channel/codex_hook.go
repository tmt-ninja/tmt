//go:build darwin || linux

package channel

import (
	"context"
	"encoding/hex"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	codexHookBinding    = "TMT_CODEX_CHANNEL_BINDING"
	codexHookGeneration = "TMT_CODEX_CHANNEL_GENERATION"
)

type CodexHookScope struct {
	binding, generation string
}

// ReadCodexHookScope distinguishes no locator from a partial or invalid one.
func ReadCodexHookScope(lookup func(string) (string, bool)) (CodexHookScope, bool) {
	if lookup == nil {
		return CodexHookScope{}, false
	}
	binding, hasBinding := lookup(codexHookBinding)
	generation, hasGeneration := lookup(codexHookGeneration)
	return CodexHookScope{binding, generation}, hasBinding || hasGeneration
}

// ValidCodexAdmissionBinding mirrors the UUID syntax checked by native
// Store::path before reading the literal locator filename. Lease lookup
// still requires canonical UUIDs.
func ValidCodexAdmissionBinding(binding string) bool {
	switch len(binding) {
	case 32:
		_, err := hex.DecodeString(binding)
		return err == nil
	case 38:
		if binding[0] != '{' || binding[37] != '}' {
			return false
		}
		binding = binding[1:37]
	case 45:
		const prefix = "urn:uuid:"
		if !strings.HasPrefix(binding, prefix) {
			return false
		}
		binding = binding[len(prefix):]
	}
	return core.ValidUUID(strings.ToLower(binding))
}

func (r codexRecord) hookEnv() []string {
	return []string{codexHookBinding + "=" + r.BindingID, codexHookGeneration + "=" + r.Generation}
}

// CodexHookLease holds a read-only, generation-scoped lease snapshot.
// It is a locator until the current binding and caller are proved.
type CodexHookLease struct {
	root   home.Root
	record codexRecord
}

func (l CodexHookLease) IdentityID() core.IdentityID {
	if l.record.Attribution == nil {
		return ""
	}
	return core.IdentityID(l.record.Attribution.IdentityID)
}

// MatchesReadyServerPID ties host attribution to the exact lease candidate.
func (l CodexHookLease) MatchesReadyServerPID(pid int) bool {
	return pid > 0 && l.record.Ready != nil && l.record.Ready.Server.PID == uint64(pid)
}

func (l CodexHookLease) MatchesBinding(identity core.Identity, binding core.Binding) bool {
	return string(binding.ID) == l.record.BindingID && identity.ID == binding.IdentityID &&
		l.record.Attribution != nil && *l.record.Attribution == *codexAttributionFor(identity, binding)
}

// FindCodexHookLease waits only on an exact fresh generation when native
// would wait for foreground admission. Missing or wrong scope is no lease.
func FindCodexHookLease(ctx context.Context, root home.Root, scope CodexHookScope, session string, wait bool) (*CodexHookLease, error) {
	if !core.ValidUUID(scope.binding) || !core.ValidUUID(scope.generation) {
		return nil, nil
	}
	dir, err := openCodexDir(root, false)
	if errors.Is(err, errNoChannelDirectory) || errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.close()
	admission, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		record, err := dir.readCodex(scope.binding)
		if err != nil || record == nil || record.Generation != scope.generation || record.Attribution == nil {
			return nil, err
		}
		if record.Ready != nil {
			if record.Ready.Thread == session && record.Foreground.Process != nil {
				return &CodexHookLease{root, *record}, nil
			}
			return nil, nil
		}
		if !wait || record.Fresh == nil || record.Fresh.Thread != nil && *record.Fresh.Thread != session {
			return nil, nil
		}
		select {
		case <-ticker.C:
		case <-admission.Done():
			return nil, admission.Err()
		}
	}
}

// ErrCodexDigestForegroundUnproved reports that the exact app-server was
// proved, but the lease owner or foreground runtime is no longer proved live.
var ErrCodexDigestForegroundUnproved = errors.New("shared Codex foreground or owner is not proved live")

// Prove maps the actual app-server callback to the existing recorded
// foreground key. It never grants admission to the server itself.
func (l CodexHookLease) Prove(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, observer runtime.Observer, caller int,
) (bool, error) {
	return l.prove(ctx, identity, binding, probe, observer, caller, false)
}

// ProveDigest distinguishes app-server and activity liveness refusals for full Digest.
func (l CodexHookLease) ProveDigest(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, observer runtime.Observer, caller int,
) (bool, error) {
	return l.prove(ctx, identity, binding, probe, observer, caller, true)
}

func (l CodexHookLease) prove(ctx context.Context, identity core.Identity, binding core.Binding,
	probe core.EndpointProbe, observer runtime.Observer, caller int, fullDigest bool,
) (bool, error) {
	state, pane := core.EvaluateBinding(identity, &binding, probe)
	if !l.MatchesBinding(identity, binding) || state != core.BindingActive || pane == nil ||
		pane.Incarnation == nil || binding.PaneIncarnation == nil || *pane.Incarnation != *binding.PaneIncarnation {
		return false, nil
	}
	session := binding.Session
	r := l.record
	if r.Ready == nil || r.Foreground.Process == nil ||
		session.Runtime == nil || session.LaunchOwner == nil || session.PlainProgram != nil ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != r.Ready.Thread ||
		storedProcess(*session.Runtime) != *r.Foreground.Process || storedProcess(*session.LaunchOwner) != r.LaunchOwner ||
		*r.Foreground.Process == r.Ready.Server {
		return false, nil
	}
	proveServer := observer.ProveSharedCodexHook
	if fullDigest {
		proveServer = observer.ProveSharedCodexDigestHook
	}
	server, err := proveServer(ctx, caller, r.Ready.Server.incarnation())
	if err != nil || !server {
		return false, err
	}
	if processState(ctx, observer, r.LaunchOwner) != runtime.Alive ||
		processState(ctx, observer, *r.Foreground.Process) != runtime.Alive {
		if fullDigest {
			return false, ErrCodexDigestForegroundUnproved
		}
		return false, nil
	}
	dir, err := openCodexDir(l.root, false)
	if err != nil {
		return false, err
	}
	defer dir.close()
	current, err := dir.readCodex(r.BindingID)
	return err == nil && ctx.Err() == nil && reflect.DeepEqual(current, &r), err
}
