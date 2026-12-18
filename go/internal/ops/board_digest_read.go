package ops

import (
	"slices"
	"time"
)

// The configured extensions supply their own labels. An explicitly empty
// list disables even the default Digest source.
func (c *Config) labelSources() ([]string, *SquadError) {
	item := c.document.Get("labels")
	invalid := invalidConfig("Use labels.sources with up to eight distinct extension names.")
	if item == nil {
		return []string{"digest"}, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return nil, invalid
	}
	for _, key := range table.Keys() {
		if key != "sources" {
			return nil, invalid
		}
	}
	if table.Get("sources") == nil {
		return []string{"digest"}, nil
	}
	values, ok := table.Get("sources").([]any)
	if !ok || len(values) > 8 {
		return nil, invalid
	}
	var names []string
	for _, raw := range values {
		name, ok := raw.(string)
		if !ok || name == "" || name == "ops" || slices.Contains(names, name) {
			return nil, invalid
		}
		for i, r := range name {
			if r >= 'a' && r <= 'z' || i > 0 && (r >= '0' && r <= '9' || r == '-') {
				continue
			}
			return nil, invalid
		}
		names = append(names, name)
	}
	return names, nil
}

type boardDigest struct {
	trials                         map[trialKey]trialRead
	reportReading                  bool
	reportPath                     string
	reportNext                     [3]time.Time
	reading, writing, opening, due bool
	window                         DigestWindow
	held                           *heldPanel
	cells, painting                []heldCell
	hover                          *OpsTarget
	last                           map[string]time.Time
	menu                           *digestMenu
}

func (a *boardApp) digestViewed(view *boardView) {
	a.digest.due = true
	if view.home != nil && view.home.workspace.labelProblem != nil {
		a.notice = &boardNotice{text: view.home.workspace.labelProblem.Message, failed: true}
	}
	if view.home == nil || !slices.Contains(view.home.workspace.labelSources, "digest") {
		a.labels = suppliedLabels{}
		a.digest.reportNext = [3]time.Time{}
		a.digest.trials = nil
	} else if a.labels.digestSource == 0 {
		a.labels.digestSource = 1
	}
}

func (a *boardApp) digestReadJobs() []LaneJob {
	d := &a.digest
	if d.reading || d.writing || a.snapshot() == nil || (!d.due && d.window == a.reportWindow() && d.last != nil) {
		return nil
	}
	d.reading, d.due = true, false
	window := a.reportWindow()
	path := a.snapshot().ConfigPath
	sources := slices.Clone(a.snapshot().labelSources)
	return []LaneJob{{work: func(core *Core) func(*boardApp) {
		var fresh []labelSource
		deadline := time.Now().Add(5 * time.Second)
		for _, name := range sources {
			args := []string{name, "status"}
			if name == "digest" && window != DigestDay {
				args = append(args, "--window", window.argument())
			}
			left := time.Until(deadline)
			if left <= 0 {
				break
			}
			doc, e := core.JSONWithin(args, left)
			if e != nil {
				continue
			}
			if snap, ok := parseLabelSnapshot(name, doc); ok {
				fresh = append(fresh, labelSource{name, snap})
			}
		}
		return func(a *boardApp) {
			d := &a.digest
			d.reading = false
			if d.writing || a.reportWindow() != window || a.snapshot() == nil || a.snapshot().ConfigPath != path || !slices.Equal(a.snapshot().labelSources, sources) {
				d.due = true
				return
			}
			a.applyDigestLabels(sources, fresh, window, time.Now())
		}
	}}}
}

// Keep a transiently unavailable source for at most thirty seconds. A
// retained value is evidence for display only and cannot offer actions.
func (a *boardApp) applyDigestLabels(names []string, fresh []labelSource, window DigestWindow, now time.Time) {
	d := &a.digest
	if d.last == nil || d.window != window {
		d.last = map[string]time.Time{}
	}
	d.window = window
	prior := a.labels.sources
	a.labels.sources = nil
	a.labels.digestSource = 0
	for _, name := range names {
		if name == "digest" {
			a.labels.digestSource = 2
		}
		matches := func(s labelSource) bool { return s.name == name }
		if i := slices.IndexFunc(fresh, matches); i >= 0 {
			a.labels.sources = append(a.labels.sources, fresh[i])
			d.last[name] = now
		} else if i := slices.IndexFunc(prior, matches); i >= 0 && now.Sub(d.last[name]) <= 30*time.Second {
			old := prior[i]
			old.snapshot.stale = true
			a.labels.sources = append(a.labels.sources, old)
		}
	}
	if a.labels.digestSource == 0 {
		d.trials = nil
		a.labels.settled = [3]*settledReport{}
	}
}

// Fetch one read-only settlement report per period, behind the foreground
// reads. Navigation, hover and repaint only consult the held observation.
func (a *boardApp) settlementJob(now time.Time) (LaneJob, bool) {
	d, ws, w := &a.digest, a.snapshot(), a.reportWindow()
	if ws == nil || d.reportReading || !a.digestPanels().Shown(DigestChart) || !slices.Contains(ws.labelSources, "digest") {
		return LaneJob{}, false
	}
	path := ws.ConfigPath
	if d.reportPath != path {
		d.reportPath = path
		d.trials = nil
		d.reportNext = [3]time.Time{}
		a.labels.settled = [3]*settledReport{}
	}
	if a.showImpact() && a.orch.trialMinutes != 0 {
		return a.trialJob(now, path)
	}
	if now.Before(d.reportNext[w]) {
		return LaneJob{}, false
	}
	d.reportReading = true
	return LaneJob{work: func(core *Core) func(*boardApp) {
		value, err := core.JSONWithin([]string{"digest", "decisions", "--report", "--since", w.argument()}, 3*time.Second)
		var report *settledReport
		if err == nil {
			report = settledReportFromDocument(w, value)
		}
		return func(app *boardApp) {
			app.digest.reportReading = false
			current := app.snapshot()
			if current == nil || current.ConfigPath != path || !slices.Contains(current.labelSources, "digest") {
				return
			}
			app.digest.reportNext[w] = time.Now().Add(time.Minute)
			app.labels.replaceSettled(w, report)
		}
	}}, true
}
