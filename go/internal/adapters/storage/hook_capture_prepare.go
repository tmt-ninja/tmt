package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/internal/sqliteopen"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// OpenExistingCapture opens the bounded provider hook store. Like native
// open_hook_with_wait it follows a database link and disables SQLite's
// last-close checkpoint. An absent database returns a nil store.
func OpenExistingCapture(ctx context.Context, root home.Root, wait time.Duration) (*Storage, error) {
	allowance := time.Now().Add(wait)
	if !filepath.IsAbs(root.Dir) || !home.IsDatabaseOf(root.Dir, root.Database) {
		return nil, errors.New("invalid capture database path")
	}
	if wait < 0 || wait > 30*time.Second {
		return nil, errors.New("invalid capture writer wait")
	}
	present, err := existingCaptureDatabase(root.Database)
	if err != nil || !present {
		return nil, err
	}
	params := url.Values{"mode": {"rw"}, "_txlock": {"immediate"},
		"_pragma": {fmt.Sprintf("busy_timeout(%d)", wait.Milliseconds()), "foreign_keys(ON)"}}
	dsn := url.URL{Scheme: "file", Path: root.Database, RawQuery: params.Encode()}
	name, err := sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoCheckpointOnClose: true})
	if err != nil {
		return nil, err
	}
	store, err := openCaptureStore(ctx, root, name, true)
	if store != nil {
		store.hookAllowance = allowance
	}
	return store, err
}

// OpenHookFlusher opens an existing, current-schema database for the finite
// queue worker. Its SQLite close policy is independent of provider hook opens.
func OpenHookFlusher(ctx context.Context, root home.Root) (*Storage, error) {
	return openHookFlusher(ctx, root, 30*time.Second)
}

func openHookFlusher(ctx context.Context, root home.Root, wait time.Duration) (*Storage, error) {
	if !filepath.IsAbs(root.Dir) || !home.IsDatabaseOf(root.Dir, root.Database) {
		return nil, errors.New("invalid capture database path")
	}
	params := url.Values{"mode": {"rw"}, "_txlock": {"immediate"},
		"_pragma": {fmt.Sprintf("busy_timeout(%d)", wait.Milliseconds()), "foreign_keys(ON)"}}
	dsn := url.URL{Scheme: "file", Path: root.Database, RawQuery: params.Encode()}
	var name string
	var err error
	if root.TrialNative {
		name, err = configureTrialQueueDSN(dsn)
	} else {
		name, err = sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{NoFollow: true})
	}
	if err != nil {
		return nil, err
	}
	return openCaptureStore(ctx, root, name, false)
}

func openCaptureStore(ctx context.Context, root home.Root, name string, skipCheckpoint bool) (*Storage, error) {
	var trial *trialBackupGate
	if root.TrialNative {
		var err error
		trial, err = newTrialBackupGate(root.Database, requireCaptureSchema)
		if err != nil {
			return nil, err
		}
	}
	db, err := openSQLitePool(name)
	if err != nil {
		return nil, err
	}
	store := &Storage{db: db, path: root.Database, skipCheckpoint: skipCheckpoint, trial: trial}
	if err := store.transact(ctx, true, func(r records) error {
		if err := requireCaptureSchema(r.ctx, r.tx); err != nil {
			return err
		}
		if trial != nil {
			if err := requireTrialWAL(r.ctx, r.tx); err != nil {
				return err
			}
			return trial.checkSource()
		}
		return nil
	}); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return store, nil
}

func existingCaptureDatabase(path string) (bool, error) {
	file, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !file.Mode().IsRegular() {
		return false, errors.New("capture database is not a regular file")
	}
	return true, nil
}

func requireCaptureSchema(ctx context.Context, tx *sql.Tx) error {
	if err := validateHistoryTable(ctx, tx); err != nil {
		return err
	}
	version, err := validateHistory(ctx, tx)
	if err != nil {
		return err
	}
	if version != SchemaVersion {
		return fmt.Errorf("capture requires schema version %d, found %d", SchemaVersion, version)
	}
	return nil
}

// PrepareHookCapture mirrors native hook_queue/capture.rs::prepare: read the
// exact binding and session, preceding activity, and current batch in one
// zero-wait snapshot. Neither a batch nor a receipt is written until commit.
func (s *Storage) PrepareHookCapture(ctx context.Context, p ports.HookCapturePreparation) (*core.HookCaptureEvent, error) {
	var event *core.HookCaptureEvent
	err := s.readCaptureSnapshot(ctx, func(r records) error {
		var err error
		event, err = prepareCaptureEvent(r, p)
		return err
	})
	if err != nil {
		return nil, err
	}
	return event, nil
}

// CaptureEvent::prepare and follow_up_context open stock read-only SQLite.
func (s *Storage) readCaptureSnapshot(ctx context.Context, read func(records) error) error {
	present, err := existingCaptureDatabase(s.path)
	if err != nil || !present {
		return err
	}
	params := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(0)"}}
	dsn := url.URL{Scheme: "file", Path: s.path, RawQuery: params.Encode()}
	name, err := sqliteopen.ConfigureDSN(dsn, sqliteopen.Options{})
	if err != nil {
		return err
	}
	return readOnlySQLiteSnapshot(ctx, name, func(tx *sql.Tx) error {
		if err := requireCaptureSchema(ctx, tx); err != nil {
			return err
		}
		return read(records{ctx: ctx, tx: tx, readOnly: true})
	})
}

func prepareCaptureEvent(r records, p ports.HookCapturePreparation) (*core.HookCaptureEvent, error) {
	capture, err := readCapturePreparation(r, p, false)
	if err != nil || capture == nil {
		return nil, err
	}
	if capture.Provisional {
		batch, err := newStorageUUID()
		if err != nil {
			return nil, err
		}
		capture.Batch = &batch
	}
	id, err := newStorageUUID()
	if err != nil {
		return nil, err
	}
	if p.UsageOnly {
		// Native usage_only: no admission, no response, no provisional batch.
		capture.Admitted, capture.Response = core.HookCaptureNotApplicable, nil
		if capture.Provisional {
			capture.Batch, capture.Provisional = nil, false
		}
	}
	followUp := p.FollowUp
	if p.Interrupted && (p.Driver == piDriver || p.Driver == agyDriver) ||
		!followUp.Usage || followUp.Transcript != nil && (!utf8.ValidString(*followUp.Transcript) || len(*followUp.Transcript) > 4096) {
		followUp.Usage, followUp.Transcript = false, nil
	}
	event := core.HookCaptureEvent{Version: 1, ID: core.HookEventID(id), FollowUp: followUp, Capture: capture}
	if !event.Valid() {
		return nil, errors.New("invalid hook capture preparation")
	}
	return &event, nil
}

func readCapturePreparation(r records, p ports.HookCapturePreparation, direct bool) (*core.HookPendingCapture, error) {
	pi, agy := p.Driver == piDriver, p.Driver == agyDriver
	unowned := p.Owner == (core.ProcessIncarnation{})
	independent := (p.Driver == core.DriverClaude || p.Driver == core.DriverCodex) && unowned && independentHookHost(&p.Expected)
	fenced := pi || agy || independent
	codex := independent && p.Driver == core.DriverCodex
	// Native observe_turn also prepares a turnless Stop after launch
	// admission. The ordinary binding, owner and session checks below
	// still apply, as does the independent host fence for ownerless Stops.
	if p.UsageOnly && (p.Driver != core.DriverCodex || unowned && !codex ||
		p.Turn != nil || p.Final != nil || p.Interrupted || !p.FollowUp.Usage) {
		probeDiag("capture.prepare.nil", "line", 218, "driver", p.Driver, "session", p.ProviderSession, "interrupted", p.Interrupted)
		return nil, nil
	}
	if fenced && (p.CaptureSelectionFingerprint == "" || (p.Turn != nil) != (codex && !p.UsageOnly)) ||
		// An independent turn end carries the consented usage follow-up and
		// its transcript path as native's does (observe_turn,
		// provider_hook_command.rs:537-541); it has no launch to learn.
		independent && (p.Interrupted || p.FollowUp.Learning != nil) ||
		pi && p.Continuation || agy && p.FollowUp.Learning != nil {
		probeDiag("capture.prepare.nil", "line", 226, "driver", p.Driver, "session", p.ProviderSession, "interrupted", p.Interrupted)
		return nil, nil
	}
	binding, err := r.Bindings().FindByIdentity(p.Expected.IdentityID)
	if err != nil || binding == nil {
		return nil, err
	}
	session := binding.Session
	// An unscoped tmux or external Agy Stop is admitted on the exact row,
	// runtime and session whether or not the launch owner is retained:
	// native observe_bound_main_event_with never compares launch_owner
	// (CLI-29g). The built-in host keeps its exact-owner scope until paired.
	ownerMatches := session.LaunchOwner != nil && *session.LaunchOwner == p.Owner ||
		fenced && session.LaunchOwner == nil && unowned || agy && unowned && binding.Server.Host != "pty"
	if !matchBinding(binding, &p.Expected, false) || session.RuntimeState != "running" || !ownerMatches ||
		session.Runtime == nil || *session.Runtime != p.Runtime ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != p.ProviderSession {
		probeDiag("capture.prepare.nil", "line", 242, "driver", p.Driver, "session", p.ProviderSession, "interrupted", p.Interrupted)
		return nil, nil
	}
	// An external pane can have exec'd the verified provider. Its exact
	// recorded runtime key was checked above even when the pane start is NULL.
	// Retain the existing tmux requirement and refuse a known mismatch.
	if independent && (session.PlainProgram != nil || p.Runtime.PID == binding.PanePID &&
		(core.IncarnationsDiffer(binding.PaneIncarnation, &p.Runtime.StartIdentity) ||
			binding.Server.Host == "tmux" && binding.PaneIncarnation == nil)) {
		probeDiag("capture.prepare.nil", "line", 250, "driver", p.Driver, "session", p.ProviderSession, "interrupted", p.Interrupted)
		return nil, nil
	}
	if agy {
		ptyScope := binding.Server.Host == "pty" && (unowned || p.Runtime.PID != p.Owner.PID)
		externalScope := unowned && externalAgyBinding(binding)
		if (binding.Server.Host != "tmux" && !ptyScope && !externalScope) || session.PlainProgram != nil ||
			p.Runtime.PID == binding.PanePID && (!unowned || !binding.MatchesPaneProcessStart(p.Runtime.StartIdentity)) {
			probeDiag("capture.prepare.nil", "line", 257, "driver", p.Driver, "session", p.ProviderSession, "interrupted", p.Interrupted)
			return nil, nil
		}
	}
	if fenced {
		fence, err := captureSelectionFingerprint(r, binding.ID)
		if err != nil || fence != p.CaptureSelectionFingerprint {
			return nil, err
		}
	}
	if (pi || agy) && p.Interrupted {
		p.Final = nil
	}
	var remembered, providerSession, mode *string
	var document *string
	var version *uint16
	requiredMode := "default"
	if codex {
		requiredMode = string(core.ResumeRuntimeEmbedded)
	}
	err = r.one(`SELECT remembered_harness,provider_session_id,runtime_mode,driver_state,driver_state_version
		FROM identity_session_preferences WHERE identity_id=?`, binding.IdentityID).
		Scan(&remembered, &providerSession, &mode, &document, &version)
	if isNoRows(err) {
		probeDiag("capture.prepare.nil", "line", 280, "driver", p.Driver, "session", p.ProviderSession, "interrupted", p.Interrupted)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if remembered == nil || providerSession == nil || *remembered != string(p.Driver) || *providerSession != p.ProviderSession {
		probeDiag("capture.prepare.nil", "line", 286, "driver", p.Driver, "session", p.ProviderSession, "interrupted", p.Interrupted)
		return nil, nil
	}
	// Native Agy Stop fences the observed preference row without requiring
	// a particular mode. The other fenced drivers keep their mode rules.
	if fenced && (mode == nil || agy && !validResumeToken(*mode) || !agy && *mode != requiredMode) {
		probeDiag("capture.prepare.nil", "line", 291, "driver", p.Driver, "session", p.ProviderSession, "interrupted", p.Interrupted)
		return nil, nil
	}
	var activity *launchActivity
	if document != nil && version != nil {
		if state := readDriverState(&core.ResumeDriverState{Version: *version, JSON: *document}); state != nil {
			activity = state.activity
		}
	}
	capture := core.HookPendingCapture{Identity: binding.IdentityID, Binding: binding.ID, Provider: string(p.Driver),
		Session: p.ProviderSession, PID: p.Runtime.PID, Start: p.Runtime.StartIdentity, Turn: p.Turn}
	var batch *string
	if direct {
		batch, err = currentRememberedCaptureBatch(r, capture.Identity)
	} else {
		batch, err = openCaptureBatch(r, &capture)
	}
	if err != nil {
		return nil, err
	}
	admitted := captureAdmission(activity, p, batch != nil)
	probeDiag("capture.admission", "admitted", admitted, "activity", activity != nil && activity.State != "", "interrupted", p.Interrupted, "batch", batch != nil, "turn", p.Turn)
	if activity != nil {
		probeDiag("capture.activity", "state", activity.State, "turn", activity.Turn, "session", activity.Session == p.ProviderSession, "pid", activity.PID == p.Runtime.PID, "start", activity.Start == p.Runtime.StartIdentity, "lastMs", activity.LastActivityMs, "obsMs", p.ObservedAtMs)
	}
	provisional := batch == nil && admitted == core.HookCaptureCommitted
	fingerprint, err := captureBindingFingerprint(r, binding.IdentityID)
	if err != nil {
		return nil, err
	}
	capture.BindingFingerprint, capture.Batch, capture.Provisional = fingerprint, batch, provisional
	capture.Model, capture.Continuation, capture.Interrupted = p.Model, p.Continuation, p.Interrupted
	capture.Response, capture.NowMs, capture.Admitted = p.Final, p.ObservedAtMs, admitted
	return &capture, nil
}

func captureAdmission(activity *launchActivity, p ports.HookCapturePreparation, hasBatch bool) core.HookCaptureOutcome {
	sameTurn := activity != nil && activity.Session == p.ProviderSession && activity.PID == p.Runtime.PID &&
		activity.Start == p.Runtime.StartIdentity && equalOptionalText(activity.Turn, p.Turn)
	if sameTurn && p.ObservedAtMs >= activity.LastActivityMs {
		if activity.State != "idle" || p.Continuation && p.ObservedAtMs > activity.LastActivityMs {
			return core.HookCaptureCommitted
		}
		if !p.Continuation {
			if p.Final != nil && !p.Interrupted && hasBatch {
				return core.HookCaptureCommitted
			}
			return core.HookCaptureDuplicate
		}
	}
	if !sameTurn && !p.Interrupted {
		return core.HookCaptureNoAdmittedStart
	}
	return core.HookCaptureNotApplicable
}

func newStorageUUID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]), nil
}
