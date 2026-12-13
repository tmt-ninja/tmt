package door

import (
	"encoding/binary"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"slices"
	"sync"
	"time"
)

const (
	tabBytes  = 8192
	maxEvents = 50
	dayMS     = 86400000
)

type event map[string]any
type Diagnostics struct {
	mu        sync.Mutex
	door, tab []event
}

func (d *Diagnostics) record(e event) {
	if !d.mu.TryLock() {
		return
	}
	defer d.mu.Unlock()
	if len(d.door) == maxEvents {
		d.door = d.door[1:]
	}
	d.door = append(d.door, e)
}
func (d *Diagnostics) Snapshot(since uint64) any {
	now := uint64(time.Now().UnixMilli())
	cutoff := now - min(now, since)
	filter := func(events []event) []event {
		out := []event{}
		for _, e := range events {
			if e["atMs"].(uint64) >= cutoff {
				out = append(out, maps.Clone(e))
			}
		}
		return out
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return event{"door": filter(d.door), "tab": filter(d.tab), "sinceMs": since}
}
func (d *Diagnostics) report(data []byte, now uint64) bool {
	var rows []map[string]jsontext.Value
	if len(data) > tabBytes || json.Unmarshal(data, &rows) != nil || len(rows) < 1 || len(rows) > maxEvents {
		return false
	}
	events := make([]event, 0, len(rows))
	for _, row := range rows {
		var at uint64
		if row["atMs"].Kind() != '0' || json.Unmarshal(row["atMs"], &at) != nil || at < now-min(now, dayMS) || at > now+5000 {
			return false
		}
		e := event{"atMs": at}
		one := func(k string, choices ...string) bool {
			var v string
			if json.Unmarshal(row[k], &v) != nil || !slices.Contains(choices, v) {
				return false
			}
			e[k] = v
			return true
		}
		switch {
		case one("event", "failure"):
			if !one("cause", "access", "revoked", "expired", "mismatch", "gone", "session", "large", "unpaired", "capacity", "generic") || !one("recovery", "resync", "session", "reopen", "retry", "none") {
				return false
			}
		case one("event", "phase"):
			var elapsed uint32
			if !one("phase", "reconnect", "auth", "sync", "first-paint", "attachments-ready") || row["elapsedMs"].Kind() != '0' || json.Unmarshal(row["elapsedMs"], &elapsed) != nil || elapsed > dayMS {
				return false
			}
			e["elapsedMs"] = elapsed
		case one("event", "drop"):
			if !one("visibility", "visible", "hidden") {
				return false
			}
			if one("side", "client") {
				if !one("category", "offline", "session-ended", "resync", "connection-failure") {
					return false
				}
			} else if !one("side", "unknown") || !one("category", "close-event", "socket-error") {
				return false
			}
			if raw, ok := row["code"]; ok {
				if raw.Kind() == 'n' {
					delete(row, "code")
				} else {
					var code uint16
					if json.Unmarshal(raw, &code) != nil || code < 1000 || code >= 5000 {
						return false
					}
					e["code"] = code
				}
			}
		default:
			return false
		}
		if len(e) != len(row) {
			return false
		}
		events = append(events, e)
	}
	d.mu.Lock()
	d.tab = events
	d.mu.Unlock()
	return true
}

// frameTimes skips all payload except the two close-code bytes. A frame may
// span arbitrary reads, including splits inside the mask and extended length.
type frameTimes struct {
	header                       [14]byte
	have                         int
	remaining                    uint64
	code                         [2]byte
	copied                       int
	mask                         [4]byte
	activity, ping, pong, closed time.Time
	closeCode                    *uint16
}

func (f *frameTimes) observe(p []byte, now time.Time) {
	for len(p) > 0 {
		f.activity = now
		if f.remaining == 0 {
			if f.have < 2 {
				n := copy(f.header[f.have:2], p)
				p = p[n:]
				f.have += n
				if f.have < 2 {
					return
				}
			}
			size := f.header[1] & 127
			end := 2
			switch size {
			case 126:
				end = 4
			case 127:
				end = 10
			}
			need := end
			if f.header[1]&128 != 0 {
				need += 4
			}
			n := copy(f.header[f.have:need], p)
			p = p[n:]
			f.have += n
			if f.have < need {
				return
			}
			f.mask = [4]byte{}
			copy(f.mask[:], f.header[end:need])
			switch size {
			case 126:
				f.remaining = uint64(binary.BigEndian.Uint16(f.header[2:]))
			case 127:
				f.remaining = binary.BigEndian.Uint64(f.header[2:])
			default:
				f.remaining = uint64(size)
			}
			f.have = 0
			f.copied = 0
		}
		n := min(f.remaining, uint64(len(p)))
		op := f.header[0] & 15
		if op == 8 {
			for _, b := range p[:min(n, uint64(2-f.copied))] {
				f.code[f.copied] = b ^ f.mask[f.copied]
				f.copied++
			}
		}
		p = p[n:]
		f.remaining -= n
		if f.remaining == 0 {
			switch op {
			case 8:
				if f.closed.IsZero() {
					f.closed = now
					if c := binary.BigEndian.Uint16(f.code[:]); f.copied == 2 && c >= 1000 && c < 5000 {
						f.closeCode = &c
					}
				}
			case 9:
				f.ping = now
			case 10:
				f.pong = now
			}
		}
	}
}

type trace struct {
	d                  *Diagnostics
	start              time.Time
	browser, extension frameTimes
}

func (d *Diagnostics) open(auth, upgrade time.Duration) *trace {
	now := time.Now()
	d.record(event{"event": "opened", "atMs": uint64(now.UnixMilli()), "authMs": auth.Milliseconds(), "upgradeMs": upgrade.Milliseconds()})
	return &trace{d: d, start: now}
}
func (t *trace) Observe(browser bool, p []byte) {
	if browser {
		t.browser.observe(p, time.Now())
	} else {
		t.extension.observe(p, time.Now())
	}
}
func (t *trace) Close(reason string) {
	now := time.Now()
	age := func(at time.Time) any {
		if at.IsZero() {
			return nil
		}
		return now.Sub(at).Milliseconds()
	}
	b, x := t.browser, t.extension
	var peer, code any
	if !b.closed.IsZero() && (x.closed.IsZero() || !x.closed.Before(b.closed)) {
		peer, code = "browser", b.closeCode
	} else if !x.closed.IsZero() {
		peer, code = "extension", x.closeCode
	}
	t.d.record(event{"event": "closed", "atMs": uint64(now.UnixMilli()), "reason": reason, "elapsedMs": age(t.start), "browserActivityAgeMs": age(b.activity), "extensionActivityAgeMs": age(x.activity), "pingAgeMs": age(x.ping), "pongAgeMs": age(b.pong), "closePeer": peer, "closeCode": code})
}
