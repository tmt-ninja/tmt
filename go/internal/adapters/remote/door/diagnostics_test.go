package door

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFrameObservationSkipsDataAndHandlesSplitMaskedClose(t *testing.T) {
	var d Diagnostics
	tr := d.open(3*time.Millisecond, 7*time.Millisecond)
	fake := []byte{130, 126, 0, 4, 136, 2, 3, 232, 130, 127, 0, 0, 0, 0, 0, 0, 0, 2, 137, 0}
	for _, v := range fake {
		tr.Observe(false, []byte{v})
	}
	if !tr.extension.ping.IsZero() || !tr.extension.closed.IsZero() {
		t.Fatal("read data as control")
	}
	tr.Observe(false, []byte{137, 0})
	for _, v := range []byte{138, 0, 136, 130, 1, 2, 3, 4, 2, 234} {
		tr.Observe(true, []byte{v})
	}
	tr.Observe(false, []byte{136, 2, 3, 233})
	tr.Close("extension")
	b, _ := json.Marshal(d.Snapshot(dayMS))
	for _, field := range []string{`"closeCode":1000`, `"closePeer":"browser"`, `"authMs":3`, `"upgradeMs":7`, `"reason":"extension"`} {
		if !strings.Contains(string(b), field) {
			t.Error(field, string(b))
		}
	}
	if strings.Contains(string(b), "null") {
		t.Error(string(b))
	}
}
func TestExportDoesNotBlockObserverAndEventsStayBounded(t *testing.T) {
	var d Diagnostics
	d.mu.Lock()
	done := make(chan struct{})
	go func() { d.open(0, 0).Close("idle"); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		d.mu.Unlock()
		t.Fatal("blocked on export")
	}
	d.mu.Unlock()
	if len(d.door) != 0 {
		t.Fatal("blocked samples recorded")
	}
	for i := range 51 {
		d.open(time.Duration(i)*time.Millisecond, 0)
	}
	if len(d.door) != 50 || d.door[0]["authMs"] != int64(1) {
		t.Fatal("event retention")
	}
	now := uint64(time.Now().UnixMilli())
	row := fmt.Sprintf(`{"event":"drop","atMs":%d,"side":"client","category":"offline","visibility":"hidden","code":1000}`, now)
	for _, n := range []int{50, 51, 1} {
		b := []byte("[" + strings.Repeat(row+",", n-1) + row + "]")
		if d.report(b, now) != (n <= 50) {
			t.Fatal(n)
		}
	}
	if len(d.tab) != 1 || d.report([]byte("["+row+"]"), now-5001) || d.report([]byte("["+row+"]"), now+dayMS+1) {
		t.Error("time window")
	}
}
