package door

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

type command struct {
	Exit   int            `json:"exit"`
	Stdout jsontext.Value `json:"stdout"`
}

func TestOwnerReadVectors(t *testing.T) {
	data, err := os.ReadFile("../../../../../contracts/owner-reads-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Cases []struct {
			Name     string             `json:"name"`
			Target   string             `json:"target"`
			Chosen   bool               `json:"chosen"`
			Commands map[string]command `json:"commands"`
			Expect   map[string]any     `json:"expect"`
		} `json:"cases"`
		Forbidden []string         `json:"forbiddenInAnswers"`
		Bounds    map[string]int64 `json:"bounds"`
		Reasons   []string         `json:"reasons"`
	}
	if err := json.Unmarshal(data, &v); err != nil || len(v.Cases) == 0 || len(v.Forbidden) == 0 {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(v.Bounds, map[string]int64{"waitMs": readWait.Milliseconds(), "freshMs": readFresh.Milliseconds(), "subprocessStdoutBytes": commandBytes, "digestBytes": digestBytes, "limitsBytes": limitsBytes, "configBytes": configBytes}) || strings.Join(v.Reasons, ",") != "not_installed,core_unavailable,timeout,read_failed,too_large,not_sampled" {
		t.Fatal(v.Bounds, v.Reasons)
	}
	for _, row := range v.Cases {
		t.Run(row.Name, func(t *testing.T) {
			r := NewReads("fixed")
			calls := 0
			r.run = func(q invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
				calls++
				c, ok := row.Commands[strings.Join(q.Args, " ")]
				if !ok || q.Program != "fixed" || q.MaxStreamBytes != commandBytes || len(q.Input) > 0 {
					t.Fatal(q)
				}
				out := []byte(c.Stdout)
				if c.Stdout.Kind() == '"' {
					var raw string
					if json.Unmarshal(out, &raw) != nil {
						t.Fatal("stdout")
					}
					out = []byte(raw)
				}
				return &invoke.Output{Status: invoke.ExitStatus{Code: c.Exit}, Stdout: out}, nil
			}
			key, ok := parseRead(row.Target)
			if !ok {
				t.Fatal(row.Target)
			}
			b := r.body(t.Context(), key)
			if key.config {
				if bytes.Contains(b, []byte("writable")) {
					t.Fatal("the shared answer says what one browser may change")
				}
				var err error
				if b, err = withAccess(b, func() (bool, error) { return row.Chosen, nil }); err != nil {
					t.Fatal(err)
				}
			}
			for _, secret := range v.Forbidden {
				if bytes.Contains(b, []byte(secret)) {
					t.Fatal("private evidence")
				}
			}
			var got map[string]any
			if json.Unmarshal(b, &got) != nil || calls != 1 {
				t.Fatal(string(b))
			}
			if n, _ := got["observedAtMs"].(float64); n <= 0 {
				t.Error("no observation time")
			}
			delete(got, "observedAtMs")
			if !reflect.DeepEqual(got, row.Expect) {
				t.Errorf("got %v want %v", got, row.Expect)
			}
		})
	}
}
func TestReadDeadlinesOutputCapsAndCleanup(t *testing.T) {
	check := func(r *Reads, reason string) {
		t.Helper()
		if b := r.body(t.Context(), readTarget{}); !bytes.Contains(b, []byte(`"reason":"`+reason+`"`)) {
			t.Error(string(b))
		}
	}
	check(NewReads(t.TempDir()+"/missing"), "core_unavailable")
	for _, row := range []struct{ script, reason string }{{"exec /bin/cat /dev/zero", "too_large"}, {"while :; do :; done", "timeout"}} {
		exe := t.TempDir() + "/core"
		if err := os.WriteFile(exe, []byte("#!/bin/sh\n"+row.script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		r := NewReads(exe)
		r.wait = time.Second
		check(r, row.reason)
	}
	r := NewReads("fixed")
	r.run = func(invoke.Request, func() bool) (*invoke.Output, *invoke.Error) {
		return nil, &invoke.Error{Kind: invoke.FailureDeadline, Cleanup: invoke.CleanupUnconfirmed}
	}
	check(r, "core_unavailable")
	for _, key := range []readTarget{{}, {since: "24h"}} {
		b := key.answer(&invoke.Output{Stdout: []byte(`{"version":1,"since":"24h","limitHistory":["` + strings.Repeat("a", digestBytes) + `"]}`)})
		if !bytes.Contains(b, []byte("too_large")) {
			t.Fatal("unbounded response")
		}
	}
}
func TestReadSingleFlightFreshFailuresAndKeyIsolation(t *testing.T) {
	var calls atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	r := NewReads("fixed")
	r.run = func(q invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
		if calls.Add(1) == 1 {
			close(entered)
			<-release
		}
		return &invoke.Output{Stdout: []byte("{}")}, nil
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if b := r.body(t.Context(), readTarget{}); !bytes.Contains(b, []byte("read_failed")) {
				t.Error(string(b))
			}
		})
	}
	<-entered
	close(release)
	wg.Wait()
	r.body(t.Context(), readTarget{})
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	r.slots[readTarget{}].at = time.Now().Add(-readFresh)
	r.body(t.Context(), readTarget{})
	for _, since := range []string{"24h", "7d", "30d"} {
		for _, interval := range []string{"", "2m", "5m", "10m", "15m"} {
			key := readTarget{since: since, interval: interval}
			if interval != "" && strings.Join(key.args(), " ") != "digest decisions --report --since "+since+" --recompute "+interval+" --json" {
				t.Error(key)
			}
			r.body(t.Context(), key)
		}
	}
	if calls.Load() != 17 {
		t.Error(calls.Load())
	}
}

type authority struct {
	state               atomic.Pointer[session.State]
	calls, observations atomic.Int32
	change              string
}

func (a *authority) ContextFor(_ context.Context, cookie, _ *string) (session.Admitted, bool) {
	if cookie == nil || *cookie != "owner" {
		return session.Admitted{}, false
	}
	v := session.Admitted{Session: a.state.Load(), Context: session.DeviceContext{DeviceID: "device", GrantRevision: 1}}
	if a.calls.Add(1) == 2 {
		switch a.change {
		case "revision":
			v.Context.GrantRevision++
		case "device":
			v.Context.DeviceID = "other"
		case "end":
			a.state.Load().End()
		case "revoke":
			return session.Admitted{}, false
		}
	}
	return v, true
}
func (a *authority) ObservationContext(_ context.Context, cookie *string) (session.Admitted, bool) {
	a.observations.Add(1)
	return session.Admitted{Session: a.state.Load()}, *cookie == "owner"
}
func ownerSite(t *testing.T, change string) (*Door, *Site, *authority) {
	d, s := fixture(t)
	a := &authority{change: change}
	a.state.Store(session.NewState(time.Now))
	s.Shutdown()
	s = NewSite(s.Routes, mount.Config{Root: t.TempDir(), Origin: d.Origin, Prefix: prefix, Sessions: a}, s.Pages)
	return d, s, a
}

const ownerCookie = "Cookie: owner\r\n"

func TestOwnerReadsRecheckEvenCachedAnswers(t *testing.T) {
	for _, change := range []string{"revision", "end", "device", "revoke", ""} {
		t.Run(change, func(t *testing.T) {
			d, s, a := ownerSite(t, change)
			r := NewReads("fixed")
			s.Reads = r
			var calls atomic.Int32
			r.run = func(q invoke.Request, _ func() bool) (*invoke.Output, *invoke.Error) {
				calls.Add(1)
				return &invoke.Output{Stdout: []byte(`{"version":1,"limitHistory":[1],"since":"24h","members":[],"total":{},"recompute":{"intervalMs":120000,"estimate":true}}`)}, nil
			}
			start(t, d, s)
			for _, key := range []string{"limits", "digest/24h", "digest/savings/24h/2m", "shell"} {
				p := prefix + "/x/-/" + key
				exchange(t, d, request(d, "GET", p, "", ""), 404)
				exchange(t, d, request(d, "GET", p, ownerCookie+"Sec-Fetch-Site: cross-site\r\n", ""), 403)
				exchange(t, d, request(d, "GET", p, ownerCookie+"Sec-Fetch-Site: same-site\r\n", ""), 403)
				exchange(t, d, request(d, "POST", p, ownerCookie, ""), 404)
				exchange(t, d, request(d, "GET", p, ownerCookie, "x"), 404)
				if change == "end" && a.state.Load().Ended() {
					a.state.Store(session.NewState(time.Now))
				}
				a.calls.Store(0)
				status := 404
				if change == "" {
					status = 200
				}
				h, b := split(t, exchange(t, d, request(d, "GET", p, ownerCookie, ""), status))
				if !strings.Contains(h, "content-type: application/json") || a.calls.Load() != 2 || status == 404 && b != "{}" || status == 200 && !strings.Contains(b, `"version":1`) {
					t.Error(key, h, b)
				}
				if change == "" && key != "shell" {
					a.calls.Store(0)
					_, again := split(t, exchange(t, d, request(d, "GET", p, ownerCookie, ""), 200))
					if again != b || a.calls.Load() != 2 || !strings.Contains(b, `"state":"ok"`) {
						t.Error(again)
					}
				}
			}
			if calls.Load() != 3 {
				t.Fatal(calls.Load())
			}
		})
	}
}
func TestObservationNeverRefreshesIdleOrAcceptsForeignData(t *testing.T) {
	d, s, a := ownerSite(t, "")
	s.Diagnostics = &Diagnostics{}
	start(t, d, s)
	p := prefix + "/x/-/diagnostics"
	fields := ownerCookie + "Origin: " + d.Origin + "\r\n"
	b := fmt.Sprintf(`[{"event":"phase","atMs":%d,"phase":"sync","elapsedMs":10}]`, time.Now().UnixMilli())
	exchange(t, d, request(d, "POST", p, fields+jsonType, b), 204)
	exchange(t, d, request(d, "POST", p, fields, b), 400)
	exchange(t, d, request(d, "POST", p, fields+jsonType, "[]"), 400)
	exchange(t, d, request(d, "POST", p, fields+jsonType+"Sec-Fetch-Site: cross-site\r\n", b), 403)
	exchange(t, d, request(d, "POST", p, fields+jsonType+"Sec-Fetch-Site: same-site\r\n", b), 403)
	exchange(t, d, request(d, "POST", p, fields+jsonType+"Sec-Fetch-Site: none\r\n", b), 403)
	a.state.Load().End()
	exchange(t, d, request(d, "POST", p, fields+jsonType, b), 404)
	if a.calls.Load() != 0 || a.observations.Load() != 4 || len(s.Diagnostics.Snapshot(dayMS).(event)["tab"].([]event)) != 1 {
		t.Error("observation touched session or replaced a valid report")
	}
}

func TestDisabledAndUnknownReadsNeverReachCore(t *testing.T) {
	d, s, a := ownerSite(t, "")
	start(t, d, s)
	for _, path := range []string{"limits", "digest/24h", "digest/savings/7d/5m", "ops", "digest/1h", "digest/savings/7d/1m", "members", "shell/"} {
		_, body := split(t, exchange(t, d, request(d, "GET", prefix+"/x/-/"+path, ownerCookie, ""), 404))
		if body != "{}" {
			t.Errorf("%s disclosed %s", path, body)
		}
	}
	if a.calls.Load() != 0 {
		t.Error("disabled route touched the session")
	}
	exchange(t, d, request(d, "GET", prefix+"/x/-/shell", ownerCookie, ""), 200)
}
func TestWrongVersionRangeOrSimulationShapeNeverReturnsOK(t *testing.T) {
	simulation := readTarget{since: "7d", interval: "5m"}
	const valid = `{"version":1,"since":"7d","members":[],"total":{},"recompute":{"intervalMs":300000,"estimate":true}}`
	for _, bad := range [][2]string{{"1,", "2,"}, {"7d", "24h"}, {"[]", "null"}, {"{}", "[]"}, {"300000", "120000"}, {"true", "false"}, {"estimate", "other"}} {
		b := simulation.answer(&invoke.Output{Stdout: []byte(strings.Replace(valid, bad[0], bad[1], 1))})
		if !bytes.Contains(b, []byte(`"reason":"read_failed"`)) {
			t.Error(bad, string(b))
		}
	}
	for _, key := range []readTarget{{since: "24h"}, {since: "7d", interval: "2m"}} {
		if b := key.answer(&invoke.Output{Stdout: []byte(valid)}); !bytes.Contains(b, []byte("read_failed")) {
			t.Error(string(b))
		}
	}
}

// A page that is loaded again right after a change shows the change.
func TestASettingsAnswerIsNeverKept(t *testing.T) {
	calls := 0
	r := NewReads("fixed")
	r.run = func(invoke.Request, func() bool) (*invoke.Output, *invoke.Error) {
		calls++
		return &invoke.Output{Stdout: fmt.Appendf(nil, `{"version":1,"groups":[{"id":"all","title":"All","settings":[{"key":"preambleEvery","default":3,"value":%d}]}]}`, calls)}, nil
	}
	key, _ := parseRead("config")
	for want := 1; want <= 2; want++ {
		if b := r.body(t.Context(), key); !bytes.Contains(b, fmt.Appendf(nil, `"value":%d`, want)) {
			t.Fatalf("read %d: %s", want, b)
		}
	}
}
