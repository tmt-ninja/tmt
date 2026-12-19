package proof

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "__owner" {
		if err := Serve(context.Background(), os.Args[2], "p", os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
	os.Exit(m.Run())
}

type process struct {
	client *http.Client
	kill   func()
}

// owner starts the page's owner as a process of its own.
func owner(t testing.TB, store, socket string) process {
	t.Helper()
	_ = os.Remove(socket)
	cmd := exec.Command(os.Args[0], "__owner", store, socket)
	cmd.Stderr = os.Stderr
	must(t, cmd.Start())
	kill := sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	t.Cleanup(kill)
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		if c, err := dial(t.Context(), "", ""); err == nil {
			c.Close()
			break
		} else if time.Now().After(deadline) {
			t.Fatal("the owner did not start", err)
		}
	}
	return process{&http.Client{Transport: &http.Transport{DialContext: dial}}, kill}
}

// person types in a real connection, and comes back after it breaks.
type person struct {
	Tab
	device  string
	r       *rand.Rand
	n, made int
	stored  map[string]bool
	waits   []string // letters in the change on its way, then those after it
	flight  int
	took    []time.Duration
	seen    chan struct{}
}

func (w *person) run(ctx context.Context, p process, every time.Duration) error {
	c, _, err := websocket.Dial(ctx, fmt.Sprintf("ws://page/?device=%s&writer=%s&fresh=%v&from=%d", w.device, w.Writer, !w.Met, w.Rev), &websocket.DialOptions{HTTPClient: p.client})
	if err != nil {
		return nil
	}
	defer c.CloseNow()
	c.SetReadLimit(64 << 20)
	frames := make(chan Frame)
	go func() {
		defer close(frames)
		for {
			_, raw, err := c.Read(ctx)
			if err != nil {
				return
			}
			var f Frame
			if decodeInto(raw, &f) != nil {
				return
			}
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	first, ok := <-frames
	if !ok {
		return nil
	}
	before := w.Sending()
	if err := w.Rejoin(*first.Joined, w.Writer+"'"); err != nil {
		return err
	}
	w.settled(before)
	var sent time.Time
	send := func() error {
		change, ok := w.Next()
		if !ok {
			return nil
		}
		if w.flight == 0 {
			w.flight = len(w.waits)
		}
		raw, err := json.Marshal(Frame{Change: &change})
		if err != nil {
			return err
		}
		sent = time.Now()
		_ = c.Write(ctx, websocket.MessageText, raw)
		return nil
	}
	if err := send(); err != nil { // again, after a lost answer
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case f, ok := <-frames:
			if !ok {
				return nil
			}
			if f.Error != "" {
				return errors.New(f.Error)
			}
			mine := w.Sending()
			if err := w.take(*f.Applied); err != nil {
				return err
			}
			if mine && !w.Sending() {
				w.took = append(w.took, time.Since(sent))
				select {
				case w.seen <- struct{}{}:
				default:
				}
			}
		case <-time.After(time.Duration(w.r.Int63n(int64(every) + 1))):
			if w.Sending() {
				continue
			}
			id := blockID(w.r.Intn(4))
			at := w.r.Intn(len([]rune(w.Text(id))) + 1)
			letter := string(rune(0x20000 + w.n*10000 + w.made))
			w.made++
			w.waits = append(w.waits, letter)
			w.Type(Op{ID: id, Text: Delta{}.add(Step{Keep: at}).add(Step{Insert: letter})})
			if err := send(); err != nil {
				return err
			}
		}
	}
}

func (w *person) take(a Applied) error {
	before := w.Sending()
	if err := w.Take(a); err != nil {
		return err
	}
	w.settled(before)
	return nil
}

// settled notes the letters of a change that is now known to be stored.
func (w *person) settled(before bool) {
	if before && !w.Sending() {
		for _, letter := range w.waits[:w.flight] {
			w.stored[letter] = true
		}
		w.waits, w.flight = w.waits[w.flight:], 0
	}
}

func fourBlocks() object {
	blocks := object{}
	for n := range 4 {
		blocks[blockID(n)] = object{"type": "paragraph", "parent": "root", "pos": string(rune('a' + n)), "props": object{}, "text": text("Start.")}
	}
	return plainJSON(blocks).(object)
}

func group(n int) (people []*person, names []string) {
	for i := range n {
		name := fmt.Sprintf("d%d", i)
		names = append(names, name)
		people = append(people, &person{Tab: Tab{Writer: "w" + name}, device: name, n: i, r: rand.New(rand.NewSource(int64(i))), stored: map[string]bool{}, seen: make(chan struct{}, 1000)})
	}
	return people, names
}

// The owner's process is killed while everyone types, again and again.
func TestAKilledOwnerLosesNothing(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "po-")
	must(t, err)
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "p.db")
	store, err := OpenStore(t.Context(), path)
	must(t, err)
	all, names := group(4)
	must(t, store.Create(t.Context(), "p", fourBlocks(), names...))
	must(t, store.Close())
	r := rand.New(rand.NewSource(8101))
	const kills = 60
	resent := 0
	for round := range kills + 1 {
		p := owner(t, path, filepath.Join(dir, "s"))
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan error, len(all))
		for _, w := range all {
			if w.Sending() {
				resent++
			}
			if r.Intn(2) == 0 { // the browser goes too, and starts again from what it saved
				w.Tab = Load(w.Save())
			}
			go func() { ended <- w.run(ctx, p, 2*time.Millisecond) }()
		}
		time.Sleep(time.Duration(20+r.Intn(120)) * time.Millisecond)
		if round < kills {
			p.kill()
		}
		for range all {
			if round == kills {
				// Let each have its last change answered before it stops.
				break
			}
			if err := <-ended; err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		if round == kills {
			time.Sleep(200 * time.Millisecond)
			stop()
			for range all {
				must(t, <-ended)
			}
			p.kill()
		}
		stop()
	}
	store, err = OpenStore(t.Context(), path)
	must(t, err)
	defer store.Close()
	page, err := Open(t.Context(), store, "p")
	must(t, err)
	view, rev := page.View()
	var all4 strings.Builder
	for _, b := range view {
		all4.WriteString(b.(object)["text"].(object)["s"].(string))
	}
	stored, unsure := 0, 0
	for _, w := range all {
		t.Logf("%s typed %d letters", w.device, w.made)
		if w.made >= 10000 {
			t.Fatal("a device ran out of its own letters")
		}
		for letter := range w.stored {
			stored++
			if n := strings.Count(all4.String(), letter); n != 1 {
				t.Fatalf("%s: a confirmed letter is there %d times", w.device, n)
			}
		}
		for _, letter := range w.waits {
			unsure++
			if n := strings.Count(all4.String(), letter); n > 1 {
				t.Fatalf("%s: an unconfirmed letter is there %d times", w.device, n)
			}
		}
	}
	t.Logf("%d kills, 4 devices: %d letters confirmed and there once, %d changes sent again, %d without an answer at the end, page at revision %d", kills, stored, resent, unsure, rev)
}

// How long a change takes with several people typing as fast as a person does.
func TestManyPeopleWait(t *testing.T) {
	for _, n := range []int{3, 10, 50} {
		dir, err := os.MkdirTemp("/tmp", "po-")
		must(t, err)
		path := filepath.Join(dir, "p.db")
		store, err := OpenStore(t.Context(), path)
		must(t, err)
		all, names := group(n)
		must(t, store.Create(t.Context(), "p", fourBlocks(), names...))
		must(t, store.Close())
		p := owner(t, path, filepath.Join(dir, "s"))
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		ended := make(chan error, len(all))
		for _, w := range all {
			go func() { ended <- w.run(ctx, p, 600*time.Millisecond) }() // about three changes a second
		}
		var took []time.Duration
		for range all {
			must(t, <-ended)
		}
		stop()
		p.kill()
		for _, w := range all {
			took = append(took, w.took...)
		}
		slices.Sort(took)
		at := func(q float64) time.Duration { return took[int(q*float64(len(took)-1))].Round(10 * time.Microsecond) }
		t.Logf("%2d people: %4d changes in 5 s, from sending to the answer: median %v, 95%% %v, most %v", n, len(took), at(.5), at(.95), at(1))
		os.RemoveAll(dir)
	}
}

// What an owner that lost the page, or a removed device, still tries to write.
func TestFormerOwnerAndRemovedDeviceAreRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.db")
	store, err := OpenStore(t.Context(), path)
	must(t, err)
	defer store.Close()
	must(t, store.Create(t.Context(), "p", fourBlocks(), "a", "b"))
	old, err := Open(t.Context(), store, "p")
	must(t, err)
	join := func(p *Page, device string, from uint64) (*Sub, error) {
		sub, _, err := p.Join(t.Context(), device, "tab of "+device, from == 0, from)
		return sub, err
	}
	write := func(p *Page, from *Sub, seq, base uint64) error {
		_, err := p.Change(t.Context(), from, Change{Seq: seq, Base: base, Ops: []Op{{ID: blockID(0), Text: Delta{{Insert: "x"}}}}}, 0)
		return err
	}
	a, err := join(old, "a", 0)
	must(t, err)
	must(t, write(old, a, 1, 1))
	next, err := Open(t.Context(), store, "p")
	must(t, err)
	if err := write(old, a, 2, 2); !errors.Is(err, ErrNotOwner) {
		t.Fatal("a former owner wrote", err)
	}
	a, err = join(next, "a", 2)
	must(t, err)
	must(t, write(next, a, 2, 2))
	b, err := join(next, "b", 0)
	must(t, err)
	must(t, next.Remove(t.Context(), "b"))
	must(t, write(next, a, 3, 3))
	if a, ok := <-b.Out; ok {
		t.Fatal("a removed device got a change", a)
	}
	if err := write(next, b, 1, 4); !errors.Is(err, ErrClosed) {
		t.Fatal("a removed device wrote", err)
	}
	if _, err := join(next, "b", 3); !errors.Is(err, ErrDenied) {
		t.Fatal("a removed device came back", err)
	}
	// A copy taken while the store is in use is the same page elsewhere.
	copied := filepath.Join(t.TempDir(), "copy.db")
	must(t, store.Backup(t.Context(), copied))
	other, err := OpenStore(t.Context(), copied)
	must(t, err)
	defer other.Close()
	restored, err := Open(t.Context(), other, "p")
	must(t, err)
	x, r1 := next.View()
	y, r2 := restored.View()
	if r1 != r2 || !same(x, y) {
		t.Fatal("the restored page differs")
	}
}

func TestStoreWritesInFull(t *testing.T) {
	store, err := OpenStore(t.Context(), filepath.Join(t.TempDir(), "p.db"))
	must(t, err)
	defer store.Close()
	var sync int
	var journal string
	must(t, store.db.QueryRowContext(t.Context(), "PRAGMA synchronous").Scan(&sync))
	must(t, store.db.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&journal))
	if sync != 2 || journal != "delete" {
		t.Fatal(sync, journal)
	}
}
