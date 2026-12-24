package door

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/coresettings"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const (
	readFresh    = 5 * time.Second
	readWait     = 12 * time.Second
	commandBytes = 2 << 20
	digestBytes  = 1 << 20
	limitsBytes  = 512 << 10
	configBytes  = coresettings.CatalogBytes
)

// readTarget is one fixed read; the zero value is limits.
type readTarget struct {
	since, interval string
	config          bool
}

func parseRead(path string) (readTarget, bool) {
	var t readTarget
	if path == "limits" {
		return t, true
	}
	if path == "config" {
		t.config = true
		return t, true
	}
	p := strings.Split(path, "/")
	switch {
	case len(p) == 2 && p[0] == "digest":
		t.since = p[1]
	case len(p) == 4 && p[0] == "digest" && p[1] == "savings" && slices.Contains([]string{"2m", "5m", "10m", "15m"}, p[3]):
		t.since, t.interval = p[2], p[3]
	default:
		return t, false
	}
	return t, slices.Contains([]string{"24h", "7d", "30d"}, t.since)
}

// fresh is how long a finished answer serves other requests. Settings are never
// kept: a page that is loaded again after a change shows the change.
func (t readTarget) fresh() time.Duration {
	if t.config {
		return 0
	}
	return readFresh
}
func (t readTarget) args() []string {
	if t.config {
		return []string{"config", "ls", "--json"}
	}
	if t.since == "" {
		return []string{"ops", "limits", "--json"}
	}
	if t.interval == "" {
		return []string{"digest", "usage", "report", "--since", t.since, "--json"}
	}
	return []string{"digest", "decisions", "--report", "--since", t.since, "--recompute", t.interval, "--json"}
}

// withAccess adds to an answered settings read what the browser that asks may
// change. The answer is shared between tabs, so this part never is.
func withAccess(answer []byte, chosen func() (bool, error)) ([]byte, error) {
	var document map[string]jsontext.Value
	if err := json.Unmarshal(answer, &document); err != nil {
		return nil, err
	}
	rows, ok := document["groups"]
	if !ok {
		return answer, nil
	}
	groups, ok := coresettings.Project(rows)
	if !ok {
		return unavailable("read_failed"), nil
	}
	allowed, err := chosen()
	if err != nil {
		return nil, err
	}
	access, err := json.Marshal(groups.Access(allowed))
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(access, &document); err != nil {
		return nil, err
	}
	return json.Marshal(document, json.Deterministic(true))
}

type flight struct {
	done chan struct{}
	at   time.Time
	data []byte
}

// Reads shares one bounded invocation per key, including unavailable answers.
type Reads struct {
	Launch invoke.LaunchOptions
	exe    string
	wait   time.Duration
	run    func(invoke.Request, func() bool) (*invoke.Output, *invoke.Error)
	mu     sync.Mutex
	slots  map[readTarget]*flight
}

func NewReads(exe string) *Reads {
	return &Reads{exe: exe, wait: readWait, run: invoke.Run, slots: map[readTarget]*flight{}}
}

func (r *Reads) body(ctx context.Context, key readTarget) (data []byte) {
	parent := ctx
	ctx, cancel := context.WithTimeout(parent, r.wait)
	defer cancel()
	r.mu.Lock()
	if f := r.slots[key]; f != nil && (f.at.IsZero() || time.Since(f.at) < key.fresh()) {
		r.mu.Unlock()
		select {
		case <-f.done:
			return f.data
		case <-ctx.Done():
			return unavailable("timeout")
		}
	}
	f := &flight{done: make(chan struct{})}
	r.slots[key] = f
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		f.data = data
		if data == nil {
			delete(r.slots, key)
			f.data = unavailable("read_failed")
		}
		f.at = time.Now()
		close(f.done)
	}()
	deadline, _ := ctx.Deadline()
	out, err := r.run(invoke.Request{Program: r.exe, Args: key.args(), Deadline: deadline, MaxStreamBytes: commandBytes, Launch: r.Launch}, func() bool { return parent.Err() != nil })
	if err != nil {
		if err.Cleanup != invoke.CleanupUnconfirmed {
			switch err.Kind {
			case invoke.FailureDeadline:
				return unavailable("timeout")
			case invoke.FailureOutputLimit:
				return unavailable("too_large")
			}
		}
		return unavailable("core_unavailable")
	}
	return key.answer(out)
}
func unavailable(reason string) []byte {
	b, _ := json.Marshal(map[string]any{"version": 1, "state": "unavailable", "observedAtMs": time.Now().UnixMilli(), "reason": reason}, json.Deterministic(true))
	return b
}
func (t readTarget) answer(out *invoke.Output) []byte {
	var report map[string]jsontext.Value
	if json.Unmarshal(out.Stdout, &report) != nil {
		return unavailable("read_failed")
	}
	if !out.Status.Success() {
		var e struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(report["error"], &e) == nil && e.Code == "USAGE_ERROR" {
			return unavailable("not_installed")
		}
		return unavailable("read_failed")
	}
	if string(report["version"]) != "1" {
		return unavailable("read_failed")
	}
	payload := map[string]any{"version": 1, "state": "ok", "observedAtMs": time.Now().UnixMilli()}
	limit := digestBytes
	if t.config {
		limit = configBytes
		groups, ok := coresettings.Project(report["groups"])
		if !ok {
			return unavailable("read_failed")
		}
		payload["groups"] = groups
	} else if t.since == "" {
		limit = limitsBytes
		var history []jsontext.Value
		if json.Unmarshal(report["limitHistory"], &history) != nil || history == nil {
			return unavailable("read_failed")
		}
		if len(history) == 0 {
			return unavailable("not_sampled")
		}
		payload["limitHistory"] = history
	} else {
		var since string
		if json.Unmarshal(report["since"], &since) != nil || since != t.since {
			return unavailable("read_failed")
		}
		payload["since"] = t.since
		payload["report"] = report
		if t.interval != "" {
			var sim struct {
				Interval int64 `json:"intervalMs"`
				Estimate bool  `json:"estimate"`
			}
			duration, _ := time.ParseDuration(t.interval)
			if report["members"].Kind() != '[' || report["total"].Kind() != '{' || json.Unmarshal(report["recompute"], &sim) != nil || !sim.Estimate || sim.Interval != duration.Milliseconds() {
				return unavailable("read_failed")
			}
			payload["interval"] = t.interval
		}
	}
	b, err := json.Marshal(payload, json.Deterministic(true))
	if err != nil {
		return unavailable("read_failed")
	}
	if len(b) > limit {
		return unavailable("too_large")
	}
	return b
}
