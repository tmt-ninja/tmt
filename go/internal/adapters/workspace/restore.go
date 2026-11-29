package workspace

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type LayoutRestoreResult struct {
	Sessions  []RestoreSessionResult `json:"sessions"`
	Windows   []RestoreCoordinate    `json:"windows"`
	Panes     []RestoreCoordinate    `json:"panes"`
	Fallbacks []RestoreFallback      `json:"fallbacks"`
	Failures  []string               `json:"failures"`
	Revival   []RestoreOmission      `json:"revival,omitempty"`
}

type RestoreSessionResult struct {
	Recorded          string  `json:"recorded"`
	Name              string  `json:"name"`
	Action            string  `json:"action"`
	Native            *string `json:"native"`
	RestoredAs        *string `json:"restoredAs"`
	RetainedBootstrap *string `json:"retainedBootstrap"`
	RetainedReason    *string `json:"retainedReason,omitempty"`
}

type RestoreCoordinate struct {
	Recorded string `json:"recorded"`
	Native   string `json:"native"`
}

type RestoreFallback struct {
	Pane   string `json:"pane"`
	Wanted string `json:"wanted"`
	Used   string `json:"used"`
}

type RestoreOmission struct {
	Recorded string  `json:"recorded"`
	Native   *string `json:"native"`
	Name     string  `json:"name"`
	Status   string  `json:"status"`
	Message  string  `json:"message"`
}

func (r PreparedLayout) Document() Document { return r.document }

// Restore applies only the admitted layout. It recreates plain shells and
// uses only exact, invocation-owned targets issued by the guarded tmux host.
func (r PreparedLayout) Restore(ctx context.Context, client tmux.Client, root home.Root, explicitGeneration bool) (LayoutRestoreResult, error) {
	snapshot := r.document.Snapshot
	budget := min(20*time.Second+time.Duration(len(snapshot.Panes))*500*time.Millisecond, 2*time.Minute)
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	host, err := client.BeginWorkspaceRestore(ctx, snapshot.Server.Socket)
	if err != nil {
		return LayoutRestoreResult{}, err
	}
	observed, err := host.RestoreSessions(ctx)
	if err != nil {
		return LayoutRestoreResult{}, err
	}
	live := make([]restoreLiveSession, 0, len(observed))
	fresh := make(map[string]tmux.RestoredTarget)
	for _, session := range observed {
		row := restoreLiveSession{name: session.Name, marker: session.Marker}
		if session.Fresh != nil {
			row.freshWindow = &session.Fresh.Index
			fresh[session.Name] = *session.Fresh
		}
		live = append(live, row)
	}
	sessions, err := planRestoreSessions(snapshot, live)
	if err != nil {
		return LayoutRestoreResult{}, err
	}
	state := restoreApplication{
		host: host, snapshot: snapshot, owned: make(map[string]tmux.RestoredTarget),
		windows: make(map[string]restoreWindow, len(r.windows)),
		result: LayoutRestoreResult{Sessions: []RestoreSessionResult{}, Windows: []RestoreCoordinate{},
			Panes: []RestoreCoordinate{}, Fallbacks: []RestoreFallback{}, Failures: []string{}},
	}
	for _, window := range r.windows {
		state.windows[window.window.ID] = window
		for _, pane := range window.floating {
			row := RestoreOmission{Recorded: pane.ID, Name: pane.ID, Status: "skipped", Message: "skipped (floating pane)"}
			if pane.Identity != nil || pane.Command != nil {
				row.Status, row.Message = "needs_you", "needs you (floating pane is not restored; start it yourself)"
				if pane.Identity != nil {
					row.Name = pane.Identity.Name
				} else if len(pane.Command.Argv) > 1 {
					row.Name = pane.Command.Argv[1]
				}
			}
			state.result.Revival = append(state.result.Revival, row)
		}
	}
	for _, plan := range sessions {
		row := RestoreSessionResult{Recorded: plan.recorded.ID, Name: plan.recorded.Name, Action: plan.action}
		switch {
		case plan.action == "skip_existing":
		case len(state.result.Failures) != 0:
			row.Action = "not_attempted"
		default:
			if plan.action == "merge" || plan.name != plan.recorded.Name {
				row.RestoredAs = &plan.name
			}
			if err := state.applySession(ctx, plan, fresh[plan.name], &row); err != nil {
				row.Action = "partial"
				state.result.Failures = append(state.result.Failures, fmt.Sprintf("Session %q: %s", row.Name, err))
			}
		}
		state.result.Sessions = append(state.result.Sessions, row)
	}
	if len(state.result.Failures) == 0 && explicitGeneration && r.document.Generation != nil {
		var expected *string
		if r.document.Baseline != nil {
			expected = &r.document.Baseline.ID
		}
		if _, err := AcceptRestoredGeneration(root, snapshot.Server.Socket, r.document.Generation.ID, expected); err != nil {
			state.result.Failures = append(state.result.Failures, "Restored, but could not record this as the recovery choice: "+err.Error())
		}
	}
	return state.result, nil
}

type restoreApplication struct {
	host     *tmux.WorkspaceRestoreHost
	snapshot Snapshot
	windows  map[string]restoreWindow
	owned    map[string]tmux.RestoredTarget
	result   LayoutRestoreResult
}

func (r *restoreApplication) applySession(ctx context.Context, plan restoreSessionPlan, anchor tmux.RestoredTarget, result *RestoreSessionResult) error {
	merged := plan.action == "merge"
	if !merged {
		seed := plan.seedWindow
		bootstrap := seed == ""
		if bootstrap {
			seed = plan.links[0].window
		}
		window := r.windows[seed]
		name, cwd := "tmt-restore-bootstrap", window.panes[0].Cwd
		if !bootstrap {
			name, cwd = window.window.Name, r.chooseDirectory(window.panes[0])
		} else {
			cwd = restoreDirectory(cwd)
		}
		var err error
		anchor, err = r.host.CreateSession(ctx, plan.name, name, cwd, window.window.Width, window.window.Height, bootstrap)
		if anchor.Session != "" {
			result.Native = &anchor.Session
			if bootstrap {
				result.RetainedBootstrap = &anchor.Pane
			}
		}
		if err != nil {
			return err
		}
		if err := r.host.MarkSession(ctx, anchor, "unfinished"); err != nil {
			return err
		}
		index := anchor.Index
		if bootstrap {
			index = *plan.bootstrap
		} else {
			for _, link := range plan.links {
				if link.window == seed {
					index = link.index
					break
				}
			}
		}
		if anchor.Index != index {
			if err := r.host.MoveWindow(ctx, anchor, index); err != nil {
				return err
			}
		}
		if !bootstrap {
			if err := r.applyWindow(ctx, window, anchor, cwd); err != nil {
				return err
			}
		}
	} else {
		result.Native = &anchor.Session
	}
	for _, link := range plan.links {
		if link.window == plan.seedWindow {
			continue
		}
		if !link.create {
			owned, exists := r.owned[link.window]
			if !exists {
				return errRestoreTopology
			}
			if err := r.host.LinkWindow(ctx, anchor, owned, link.index); err != nil {
				return err
			}
			continue
		}
		window := r.windows[link.window]
		cwd := r.chooseDirectory(window.panes[0])
		target, err := r.host.CreateWindow(ctx, anchor, link.index, window.window.Name, cwd)
		if err != nil {
			return err
		}
		if err := r.applyWindow(ctx, window, target, cwd); err != nil {
			return err
		}
	}
	if !merged {
		for _, link := range plan.links {
			if link.active {
				window, exists := r.owned[link.window]
				if !exists {
					return errRestoreTopology
				}
				if err := r.host.SelectWindow(ctx, anchor, window, link.index); err != nil {
					return err
				}
				break
			}
		}
	}
	if err := r.host.MarkSession(ctx, anchor, restoredSessionMarker(r.snapshot, plan.recorded)); err != nil {
		return err
	}
	if result.RetainedBootstrap != nil {
		if err := r.host.RemoveBootstrap(ctx, anchor); err != nil {
			return err
		}
		result.RetainedBootstrap = nil
	}
	result.Action = "created"
	if merged {
		result.Action = "merged"
	}
	return nil
}

func (r *restoreApplication) applyWindow(ctx context.Context, window restoreWindow, first tmux.RestoredTarget, cwd string) (resultErr error) {
	windowID := window.window.ID
	r.owned[windowID] = first
	r.result.Windows = append(r.result.Windows, RestoreCoordinate{Recorded: windowID, Native: first.Window})
	panes := map[string]tmux.RestoredTarget{window.panes[0].ID: first}
	r.result.Panes = append(r.result.Panes, RestoreCoordinate{Recorded: window.panes[0].ID, Native: first.Pane})
	if err := r.verifyDirectory(ctx, first, cwd); err != nil {
		return err
	}
	if err := r.host.SetBorderStatus(ctx, first, window.borderStatus); err != nil {
		return err
	}
	defer func() {
		// Even after a timed-out layout, release only this exact pane's size option.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		resultErr = errors.Join(resultErr, r.host.ReleaseWindowSize(cleanup, first))
	}()
	if err := r.host.SetWindowSize(ctx, first, window.window.Width, window.window.Height); err != nil {
		return err
	}
	byID := make(map[string]SnapshotPane, len(window.panes))
	for _, pane := range window.panes {
		byID[pane.ID] = pane
	}
	for _, split := range window.splits {
		id := savedPaneID(split.created)
		cwd := r.chooseDirectory(byID[id])
		created, err := r.host.SplitWindow(ctx, panes[savedPaneID(split.target)], split.axis == 'h', split.extent, cwd)
		if err != nil {
			return err
		}
		panes[id] = created
		r.result.Panes = append(r.result.Panes, RestoreCoordinate{Recorded: id, Native: created.Pane})
		if err := r.verifyDirectory(ctx, created, cwd); err != nil {
			return err
		}
	}
	raw, err := r.host.WindowLayout(ctx, first)
	if err != nil {
		return err
	}
	layout, err := window.layoutForServer(raw)
	if err != nil {
		return err
	}
	if err := r.host.SelectLayout(ctx, first, layout); err != nil {
		return err
	}
	active, restored := panes[window.window.ActivePane]
	if !restored {
		// A floating pane has no new target. Its omission is reported.
		active = first
	}
	return r.host.SelectPane(ctx, active, window.zoomed)
}

func (r *restoreApplication) verifyDirectory(ctx context.Context, target tmux.RestoredTarget, cwd string) error {
	return awaitRestoreDirectory(ctx, cwd, func(ctx context.Context) (string, error) {
		return r.host.PaneDirectory(ctx, target)
	})
}

// Linux can report the inherited directory while the new shell is entering
// its -c directory. Keep observing the exact pane until its cwd is available.
func awaitRestoreDirectory(ctx context.Context, cwd string, observe func(context.Context) (string, error)) error {
	want, err := os.Stat(cwd)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	retry := time.NewTicker(10 * time.Millisecond)
	defer retry.Stop()
	for {
		actual, err := observe(ctx)
		if err != nil {
			return err
		}
		if got, err := os.Stat(actual); err == nil && os.SameFile(got, want) {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("A restored pane opened in %q instead of %q, so the restore stopped. Check that the directory is reachable and is not a link that moved, then restore again", actual, cwd)
		case <-retry.C:
		}
	}
}

func (r *restoreApplication) chooseDirectory(pane SnapshotPane) string {
	cwd := restoreDirectory(pane.Cwd)
	if cwd != pane.Cwd {
		r.result.Fallbacks = append(r.result.Fallbacks, RestoreFallback{Pane: pane.ID, Wanted: pane.Cwd, Used: cwd})
	}
	return cwd
}

func restoreDirectory(cwd string) string {
	for {
		if info, err := os.Stat(cwd); err == nil && info.IsDir() {
			return cwd
		}
		parent := filepath.Dir(cwd)
		if parent == cwd {
			return "/"
		}
		cwd = parent
	}
}

// WriteRestoreReport replaces the private last report with complete staged
// bytes. The report is diagnostic and never grants recovery authority.
func WriteRestoreReport(homeRoot home.Root, value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if len(data) > maxDocumentBytes {
		var summary map[string]jsontext.Value
		if err := json.Unmarshal(data, &summary); err != nil {
			return "", err
		}
		for _, key := range []string{"windows", "panes", "revival", "members"} {
			delete(summary, key)
		}
		if data, err = json.Marshal(summary); err != nil {
			return "", err
		}
		if len(data) > maxDocumentBytes {
			return "", errRestoreTopology
		}
	}
	root, err := os.OpenRoot(homeRoot.Dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	directory, err := root.Open(".")
	if err != nil {
		return "", err
	}
	defer directory.Close()
	store := publicationStore{directory: directory, root: root}
	const name = "restore-last.json"
	if err := store.publishFile(name, data, publishReplace); err != nil {
		return "", err
	}
	return filepath.Join(homeRoot.Dir, name), nil
}
