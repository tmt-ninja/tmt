package run

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ops"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const chatCount = 10

// slowChatsCore installs a fake Core with one squad of chatCount members
// whose conversation reads are slow. Every API request is logged with its
// start and end, so the test sees which reads ran and when.
func slowChatsCore(t *testing.T, readDelay string) (log string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	const room = "11111111-1111-4111-8111-111111111111"
	var ids, identities, roster []string
	for i := 0; i < chatCount; i++ {
		id := fmt.Sprintf("22222222-2222-4222-8222-2222222222%02d", i)
		name := fmt.Sprintf("chat-%02d", i)
		ids = append(ids, `"`+id+`"`)
		identities = append(identities, `{"id":"`+id+`","name":"`+name+`","lifetime":"saved","presence":"active","state":"working"}`)
		roster = append(roster, `{"id":"`+id+`","name":"`+name+`","lifetime":"saved","status":null,"metadata":{}}`)
	}
	roomDoc := `{"id":"` + room + `","name":"squad-product","revision":2,"retired":false,"memberIds":[` + strings.Join(ids, ",") + `]}`
	config := `{"paths":{"global":"` + filepath.Join(root, "config.toml") + `"}}`
	log = filepath.Join(root, "api.log")
	script := "#!/bin/sh\ncase \"$1\" in\n" +
		"config) printf '%s\\n' '" + config + "' ;;\n" +
		"room) printf '%s\\n' '{\"rooms\":[" + roomDoc + "]}' ;;\n" +
		"api) while read -r request || [ -n \"$request\" ]; do printf 'start %s\\n' \"$request\" >> '" + log + "'; case \"$request\" in\n" +
		"  *board.members*) printf '%s\\n' '{\"identities\":[" + strings.Join(identities, ",") + "]}' ;;\n" +
		"  *board.config*) printf '%s\\n' '" + config + "' ;;\n" +
		"  *rooms.roster*) printf '%s\\n' '{\"room\":" + roomDoc + ",\"members\":[" + strings.Join(roster, ",") + "]}' ;;\n" +
		"  *requests.list*recipientId*) sleep " + readDelay + "; printf '%s\\n' '{\"requests\":[]}' ;;\n" +
		"  *) printf '%s\\n' '{\"identityId\":\"33333333-3333-4333-8333-333333333333\",\"name\":\"Owner\"}' ;;\n" +
		"  esac; printf 'end %s\\n' \"$request\" >> '" + log + "'; done ;;\n" +
		"*) printf '%s\\n' '{}' ;;\nesac\n"
	if err := os.WriteFile(filepath.Join(root, "ops.toml"), []byte("[hosted]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "tmt")
	if err := os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_EXECUTABLE", executable)
	return log
}

// Switching chats fast ends on the last chat as soon as its own read
// returns: reads for chats already left never start (or stop at their next
// Core request), no superseded result is applied, and drawing stays at one
// frame per drain (#7784; Ben: switching chats fast felt like renders pile
// up and drain slowly).
func TestSwitchingTenChatsFastEndsOnTheLastWithoutDrainingTheOthers(t *testing.T) {
	const readSeconds = 1
	log := slowChatsCore(t, fmt.Sprint(readSeconds))
	core, failure := ops.DiscoverCore()
	if failure != nil {
		t.Fatal(failure.Message)
	}
	launch, failure := ops.AdmitBoard(core, ops.BoardOptions{})
	if failure != nil {
		t.Fatal(failure.Message)
	}
	board, failure := launch.Configure(core, func(argv []string) error { t.Errorf("the board started %v", argv); return nil })
	if failure != nil {
		t.Fatal(failure.Message)
	}
	job, ok := board.Reload()
	if !ok {
		t.Fatal("the first reload is due")
	}
	board.Apply(job.Run(core))
	reader := core.BoardReader()
	reads := StartReadLane(reader)
	key := func(kind tui.KeyCodeKind) []tui.Event {
		return []tui.Event{tui.KeyInputEvent(tui.KeyCode{Kind: kind}, tui.KeyModNone)}
	}
	// Select the squad, open it, then each chat in turn: one key per read,
	// so every chat gets its own frame and its own selection.
	steps := [][]tui.Event{key(tui.KeyDown), key(tui.KeyRight), key(tui.KeyDown)}
	for i := 1; i < chatCount; i++ {
		steps = append(steps, key(tui.KeyDown))
	}
	type painted struct {
		at   time.Time
		text string
	}
	var mu sync.Mutex
	var frames []painted
	var lastKey time.Time
	afterLastKey := -1
	input := make(chan []tui.Event, len(steps)+1)
	step := 0
	loop := &boardLoop{
		board: board, input: input,
		size: func() (int, int, error) { return 120, 36, nil },
		frame: func(width, height uint16) error {
			text := bufferText(board.Draw(width, height))
			mu.Lock()
			frames = append(frames, painted{time.Now(), text})
			mu.Unlock()
			reads.Submit(board.ReadJobs()...)
			return nil
		},
		apply: board.Input,
	}
	loop.events[2] = reads.Events()
	loop.afterIdle = func() bool {
		// Let startup reads land before typing (#7875).
		if step == 0 && !reads.idle() {
			time.Sleep(10 * time.Millisecond)
			return true
		}
		// Leave the worker running, but defer delivery from the first
		// chat until the last key has painted. This forces the late
		// working.read reply that used to repaint the selection (#8310).
		switch step {
		case len(steps) - chatCount:
			loop.events[2] = nil
		case len(steps) - 1:
			mu.Lock()
			lastKey, afterLastKey = time.Now(), len(frames)
			mu.Unlock()
		case len(steps):
			loop.events[2] = reads.Events()
			return false
		}
		input <- steps[step]
		step++
		return true
	}
	last := fmt.Sprintf("chat-%02d", chatCount-1)
	shown := func(text string) bool {
		return strings.Contains(text, last+"  COMMON POOL") && !strings.Contains(text, "Loading conversation")
	}
	done := make(chan int, 1)
	go func() { done <- loop.run() }()
	final := -1
	for deadline := time.Now().Add(time.Duration(4*chatCount*readSeconds) * time.Second); final < 0 && time.Now().Before(deadline); {
		mu.Lock()
		for i := max(afterLastKey, 0); afterLastKey >= 0 && i < len(frames); i++ {
			if shown(frames[i].text) {
				final = i
				break
			}
		}
		mu.Unlock()
		if final < 0 {
			time.Sleep(10 * time.Millisecond)
		}
	}
	input <- []tui.Event{tui.KeyInputEvent(tui.CharKey('q'), tui.KeyModNone)}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the loop did not quit")
	}
	reads.Close()
	reader.CloseReader()
	mu.Lock()
	defer mu.Unlock()
	if final < 0 {
		t.Fatalf("the board never showed %s's conversation; last frame:\n%s", last, frames[len(frames)-1].text)
	}
	// Which chats' conversation reads reached Core, request by request.
	started := map[string]int{}
	workingRead := false
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "start ") {
			continue
		}
		if strings.Contains(line, `"working.read"`) && len(started) == 0 {
			workingRead = true
		}
		if !strings.Contains(line, `"recipientId"`) {
			continue
		}
		for i := 0; i < chatCount; i++ {
			if strings.Contains(line, fmt.Sprintf("2222222222%02d\"", i)) {
				started[fmt.Sprintf("chat-%02d", i)]++
			}
		}
	}
	t.Logf("input to final frame %v (read %d s per request); frames after the last key %d; Core requests per chat %v",
		frames[final].at.Sub(lastKey).Round(time.Millisecond), readSeconds, final-afterLastKey+1, started)
	if !workingRead {
		t.Error("the first working.read must precede the conversation requests")
	}
	// One chat's full read is two requests. Only the chat whose read was
	// already in flight may have started one, and it stopped there.
	for chat, requests := range started {
		if chat != last && requests > 1 {
			t.Errorf("%s, already left, ran %d requests: %v", chat, requests, started)
		}
	}
	if left := len(started) - 1; left > 1 {
		t.Errorf("reads started for %d chats already left: %v", left, started)
	}
	if started[last] != 2 {
		t.Errorf("%s ran %d requests, want its full read of 2", last, started[last])
	}
	// Superseded results apply nothing and paint nothing: after the last
	// key the board paints its selection and then the last chat's read.
	if painted := final - afterLastKey + 1; painted > 2 {
		for i, f := range frames[afterLastKey : final+1] {
			same := i > 0 && f.text == frames[afterLastKey+i-1].text
			t.Logf("frame at +%v, identical to previous: %t", f.at.Sub(lastKey).Round(time.Microsecond), same)
		}
		t.Errorf("%d frames after the last key, want the selection and its read", painted)
	}
	// The last chat appears within one read of its own (two requests) and a
	// stopped request in flight, not after every chat's read drained.
	if took := frames[final].at.Sub(lastKey); took > time.Duration(3*readSeconds)*time.Second+time.Second {
		t.Errorf("the last chat took %v to show", took)
	}
}
