//go:build darwin || linux

package channel

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	claudeReadinessWait = 3 * time.Second
	claudeReadinessPoll = 50 * time.Millisecond
)

type SendFault string

const (
	ChannelUnverifiable  SendFault = "unverifiable"
	ChannelInvalidRecord SendFault = "invalid_record"
	ChannelMismatch      SendFault = "mismatch"
	ChannelStale         SendFault = "stale"
	ChannelNotReady      SendFault = "not_ready"
	ChannelUnreachable   SendFault = "unreachable"
	ChannelRefused       SendFault = "refused"
	ChannelTooLarge      SendFault = "too_large"
)

type SendResult struct {
	Outcome SendOutcome
	Fault   SendFault
}

type ClaudeDelivery struct {
	Root     home.Root
	Binding  core.Binding
	Identity core.Identity
	Probe    core.EndpointProbe
	Content  string
}

// EnrolledDriver selects the sole enrollment for an exact binding without
// observing its processes or opening its socket. Unreadable records deny routing.
func EnrolledDriver(root home.Root, binding core.BindingID) (core.DriverName, error) {
	id := string(binding)
	if !core.ValidUUID(id) {
		return "", ErrRecoveryID
	}
	recorded := func(place enrollmentPlace) (bool, error) {
		// Native enrolled (claude/channel.rs :299-301) is read_record by
		// path: nothing is asked of the channels directory's mode.
		dir, record, err := readEnrollment(root, place, id)
		if dir != nil {
			defer dir.close()
		}
		return record != nil, err
	}
	codex := func() (bool, error) {
		dir, record, err := readCodexEnrollment(root, id)
		if dir != nil {
			defer dir.close()
		}
		return record != nil, err
	}
	var selected core.DriverName
	for _, check := range []struct {
		driver core.DriverName
		read   func() (bool, error)
	}{
		{core.DriverClaude, func() (bool, error) { return recorded(claudePlace(root)) }},
		{core.DriverCodex, codex},
		{"pi", func() (bool, error) { return recorded(piPlace(root)) }},
	} {
		present, err := check.read()
		if err != nil {
			return "", err
		}
		if present {
			if selected != "" {
				return "", &EvidenceError{Fault: ChannelMismatch}
			}
			selected = check.driver
		}
	}
	return selected, nil
}

// SendClaude routes one already-claimed delivery through the exact binding's
// channel. Unsupported permits only the separate pane-level paste guard; all
// other outcomes forbid paste or a second channel attempt.
func SendClaude(ctx context.Context, runner ports.Process, in ClaudeDelivery) SendResult {
	if in.Binding.ID == "" {
		return SendResult{Outcome: SendUnsupported}
	}
	evidence, pane := core.EvaluateBinding(in.Identity, &in.Binding, in.Probe)
	if !filepath.IsAbs(in.Root.Dir) || evidence != core.BindingActive || pane == nil ||
		pane.Incarnation == nil || in.Binding.PaneIncarnation == nil || *pane.Incarnation != *in.Binding.PaneIncarnation ||
		!core.ValidUUID(string(in.Binding.ID)) {
		return denied(ChannelUnverifiable)
	}
	dir, err := openChannelDir(in.Root, false)
	if errors.Is(err, errNoChannelDirectory) {
		return SendResult{Outcome: SendUnsupported}
	}
	if err != nil {
		return denied(ChannelInvalidRecord)
	}
	defer dir.close()
	bindingID := string(in.Binding.ID)
	record, err := dir.readClaudeForSend(bindingID)
	if err != nil {
		return denied(ChannelInvalidRecord)
	}
	if record == nil {
		return SendResult{Outcome: SendUnsupported}
	}
	// A socket limit applies only to an enrolled launch. A verified plain
	// launch in a long state path can still use separately guarded paste.
	if !validClaudeDirectory(in.Root) {
		return denied(ChannelUnverifiable)
	}
	// Native send_within (claude/channel.rs :569-641) does not compare the
	// recorded pane: the exact launch owner and Claude decide. Removed on
	// Ben's port decision (#6938, A4).
	if record.IdentityID != string(in.Identity.ID) {
		return denied(ChannelMismatch)
	}
	session := in.Binding.Session
	if session.LaunchOwner == nil {
		return denied(ChannelMismatch)
	}
	observer := runtime.Observer{Process: runner}
	currentOwner := storedProcess(*session.LaunchOwner)
	ownerState := processState(ctx, observer, currentOwner)
	if currentOwner != record.LaunchOwner {
		if ownerState == runtime.Alive {
			return SendResult{Outcome: SendUnsupported}
		}
		return denied(ChannelMismatch)
	}
	switch ownerState {
	case runtime.Gone:
		if record.Claude != nil && record.Claude.incarnation().Valid() && session.Runtime != nil {
			current := storedProcess(*session.Runtime)
			if current != *record.Claude && processState(ctx, observer, current) == runtime.Alive {
				return SendResult{Outcome: SendUnsupported}
			}
		}
		return denied(ChannelStale)
	case runtime.Alive:
	default:
		return denied(ChannelUnverifiable)
	}
	if len(in.Content) > claudeContentLimit || !utf8.ValidString(in.Content) {
		return denied(ChannelTooLarge)
	}
	record, fault := awaitClaudeReady(ctx, dir, *record, claudeReadinessWait)
	if fault != "" {
		return denied(fault)
	}
	// Native claude/channel.rs :638-641 compares the published Claude with
	// the binding's runtime key, whatever the provider bookkeeping says:
	// an Unknown runtime state (an ended or missing provider transition)
	// keeps an enrolled live channel deliverable.
	if session.PlainProgram != nil || session.Runtime == nil ||
		*record.Claude != storedProcess(*session.Runtime) || processState(ctx, observer, *record.Claude) != runtime.Alive {
		return denied(ChannelMismatch)
	}
	if err := checkChannelPath(dir, in.Root); err != nil {
		return denied(ChannelUnverifiable)
	}
	if err := checkSocket(dir, bindingID); errors.Is(err, fs.ErrNotExist) {
		return denied(ChannelUnreachable)
	} else if err != nil {
		return denied(ChannelRefused)
	}
	connectCtx, cancel := context.WithTimeout(ctx, claudeConnectionBudget)
	conn, err := (&net.Dialer{}).DialContext(connectCtx, "unix", socketPath(in.Root, bindingID))
	cancel()
	if errors.Is(err, fs.ErrNotExist) || sys.SocketConnectionRefused(err) {
		return denied(ChannelUnreachable)
	}
	if err != nil {
		return denied(ChannelRefused)
	}
	defer conn.Close()
	if refused, ok := checkSend(ctx); !ok {
		return refused
	}
	outcome := exchangeClaude(ctx, conn, record.Generation, in.Content)
	if outcome == SendDenied {
		return denied(ChannelRefused)
	}
	return SendResult{Outcome: outcome}
}

func denied(fault SendFault) SendResult {
	return SendResult{Outcome: SendDenied, Fault: fault}
}

func awaitClaudeReady(ctx context.Context, dir *channelDir, record claudeRecord, wait time.Duration) (*claudeRecord, SendFault) {
	if record.Claude != nil {
		return &record, ""
	}
	deadline, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	tick := time.NewTicker(claudeReadinessPoll)
	defer tick.Stop()
	for {
		select {
		case <-deadline.Done():
			return nil, ChannelNotReady
		case <-tick.C:
			if deadline.Err() != nil {
				return nil, ChannelNotReady
			}
			current, err := dir.readClaudeForSend(record.BindingID)
			if err != nil {
				return nil, ChannelInvalidRecord
			}
			if current == nil || !sameClaudeEnrollment(record, *current) {
				return nil, ChannelMismatch
			}
			if current.Claude != nil {
				return current, ""
			}
		}
	}
}

func sameClaudeEnrollment(a, b claudeRecord) bool {
	aPane, bPane := a.Pane, b.Pane
	if (aPane == nil) != (bPane == nil) || aPane != nil && *aPane != *bPane {
		return false
	}
	a.Pane, a.Foreground, a.Claude = nil, nil, nil
	b.Pane, b.Foreground, b.Claude = nil, nil, nil
	return a == b
}

func checkSocket(dir *channelDir, bindingID string) error {
	info, err := dir.root.Lstat(bindingID + ".sock")
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSocket == 0 || info.Mode().Perm() != 0600 || !sys.FileOwnedByEffectiveUser(info) {
		return errors.New("channel socket is not private")
	}
	return nil
}

func checkChannelPath(dir *channelDir, root home.Root) error {
	return checkPrivatePath(dir, ClaudeDirectory(root))
}

// checkChannelPathForRead is checkChannelPath for a reader that accepted the
// channels directory as native makes it (openChannelDirForRead): the path
// must still name the opened directory, under the same mode rule.
func checkChannelPathForRead(dir *channelDir, root home.Root) error {
	return checkDirectoryPath(dir, ClaudeDirectory(root), nativeParentMode())
}

func checkPrivatePath(dir *channelDir, path string) error {
	return checkDirectoryPath(dir, path, 0077)
}

func checkDirectoryPath(dir *channelDir, path string, forbiddenMode fs.FileMode) error {
	observed, err := os.Lstat(path)
	if err != nil {
		return err
	}
	opened, err := dir.file.Stat()
	if err != nil {
		return err
	}
	mode := observed.Mode().Perm()
	if !observed.IsDir() || mode&0700 != 0700 || mode&forbiddenMode != 0 || !sys.FileOwnedByEffectiveUser(observed) ||
		!os.SameFile(observed, opened) {
		return errors.New("channel directory changed")
	}
	return nil
}

type inputCheckKey struct{}

var ErrMemberQuestion = errors.New("the member is waiting for a person to answer a question")

func WithInputCheck(ctx context.Context, check func(context.Context, func() (string, error)) error) context.Context {
	return context.WithValue(ctx, inputCheckKey{}, check)
}

func CheckMember(ctx context.Context, capture func() (string, error)) error {
	if check, ok := ctx.Value(inputCheckKey{}).(func(context.Context, func() (string, error)) error); ok {
		return check(ctx, capture)
	}
	return nil
}

func checkSend(ctx context.Context) (SendResult, bool) {
	err := CheckMember(ctx, nil)
	if errors.Is(err, ErrMemberQuestion) {
		return SendResult{Outcome: SendQuestion}, false
	}
	if err != nil {
		return denied(ChannelUnverifiable), false
	}
	return SendResult{}, true
}
