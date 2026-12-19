package serve

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"modernc.org/sqlite"
)

// The read and write path of one page, on the two fixed pages every change to
// it is compared on. The tmt-colab skill's
// references/performance.md has the commands and the meaning of each metric.
type benchPage struct {
	name                             string
	blocks, deleted, bytes, rewrites int
}

var benchPages = []benchPage{
	{name: "normal", blocks: 60, bytes: 400},
	{name: "heavy", blocks: 1300, deleted: 1170, bytes: 2900, rewrites: 2},
}

const (
	benchImages    = 8
	benchQuestions = 7
	// A mint resolves its reference, then checks it before the call, at
	// Remote's callback, at the result and when the read is confirmed.
	mintChecks = 4
)

func BenchmarkPagePath(b *testing.B) {
	for _, spec := range benchPages {
		b.Run(spec.name, func(b *testing.B) {
			fixture := benchFixture(b, spec)
			for _, op := range benchOperations {
				b.Run(op.name, func(b *testing.B) { op.run(b, openBench(b, fixture)) })
			}
		})
	}
}

var benchOperations = []struct {
	name string
	run  func(*testing.B, *benchServe)
}{
	{"size", benchSize}, {"fold", benchFold}, {"restart", benchRestart}, {"read", benchRead}, {"open", benchOpen}, {"edit", benchEdit},
	{"answer", benchAnswer}, {"images", benchImageChecks},
}

// benchServe is one private serve over a copy of the fixture.
type benchServe struct {
	*fixture
	program string
	decodes string
	store   *storeProbe
}

// storeProbe watches the store's one connection. SQLite reads a large value
// past its page cache, so its own counters miss most of a page load; count
// the loads themselves by the one column only a load selects.
//
// Both are taken inside the connection's own statements. Asking it from another
// goroutine while the serve uses it corrupts the driver's stack.
type storeProbe struct {
	loads, written atomic.Int64
}

var lastStore atomic.Pointer[storeProbe]

var watchStores = sync.OnceFunc(func() {
	sqlite.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, _ string) error {
		probe := &storeProbe{}
		lastStore.Store(probe)
		return conn.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, table, column, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthRead && table == "baselines" && column == "descriptor" {
				probe.loads.Add(1)
			}
			if action == sqlite.AuthSelect {
				if pages, _, err := conn.(sqlite.DBStatus).Status(sqlite.DBStatusCacheWrite, false); err == nil {
					probe.written.Store(int64(pages) * 4096)
				}
			}
			return sqlite.AuthorizerOK
		})
	})
})

func openBench(b *testing.B, fixture string) *benchServe {
	b.Helper()
	root, err := os.MkdirTemp("/tmp", "cb-")
	must(b, err)
	b.Cleanup(func() { must(b, os.RemoveAll(root)) })
	copyRoot(b, fixture, root)
	// Kept pages may have an older schema. Its migration is not measured, and
	// opens connections of its own.
	store, err := colabstore.Open(b.Context(), root, nil)
	must(b, err)
	must(b, store.Close())
	return serveBench(b, root)
}

func serveBench(b *testing.B, root string) *benchServe {
	b.Helper()
	watchStores()
	exe, err := os.Executable()
	must(b, err)
	dir := b.TempDir()
	program := filepath.Join(dir, "colab")
	must(b, os.Symlink(exe, program))
	must(b, os.WriteFile(program+".io", nil, 0o600))
	f := serveAt(b, root, program, "")
	must(b, f.owner.Decoder.SetDeadline(time.Minute))
	// Bind opened the store last.
	return &benchServe{fixture: f, program: program, decodes: program + ".io", store: lastStore.Load()}
}

// runDecoder is the child entry. Beside a benchmark's program it also
// records how many bytes the parent sent and received.
func runDecoder() int {
	input := heldInput()
	record, err := os.OpenFile(os.Args[0]+".io", os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return colabdecoder.RunChild(os.Args[2:], input, os.Stdout, os.Stderr)
	}
	defer record.Close()
	in, out := &counter{Reader: input}, &counter{Writer: os.Stdout}
	code := colabdecoder.RunChild(os.Args[2:], in, out, os.Stderr)
	fmt.Fprintln(record, in.n+out.n)
	return code
}

type counter struct {
	io.Reader
	io.Writer
	n int
}

func (c *counter) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	c.n += n
	return n, err
}
func (c *counter) Write(p []byte) (int, error) {
	n, err := c.Writer.Write(p)
	c.n += n
	return n, err
}

type pathCost struct{ loads, written, decodes, decoded int }

// cost reads the counters between operations: nothing else may use the
// store's one connection meanwhile.
func (s *benchServe) cost(b *testing.B) pathCost {
	b.Helper()
	s.writer.Lock()
	defer s.writer.Unlock()
	s.hub.Lock()
	defer s.hub.Unlock()
	var c pathCost
	// Any query brings the probe up to date.
	_, _, err := s.owner.Store.DatabaseBytes(b.Context())
	must(b, err)
	c.loads, c.written = int(s.store.loads.Load()), int(s.store.written.Load())
	raw, err := os.ReadFile(s.decodes)
	must(b, err)
	for line := range bytes.Lines(raw) {
		var n int
		_, err := fmt.Sscan(string(line), &n)
		must(b, err)
		c.decodes++
		c.decoded += n
	}
	return c
}

// held samples one lock and adds up the time it was taken.
func held(lock interface {
	TryLock() bool
	Unlock()
}) (stop func() time.Duration) {
	done, result := make(chan struct{}), make(chan time.Duration)
	go func() {
		var total time.Duration
		last := time.Now()
		for {
			select {
			case <-done:
				result <- total
				return
			default:
			}
			time.Sleep(20 * time.Microsecond)
			free := lock.TryLock()
			if free {
				lock.Unlock()
			}
			now := time.Now()
			if !free {
				total += now.Sub(last)
			}
			last = now
		}
	}()
	return func() time.Duration { close(done); return <-result }
}

// measure runs op and reports what one run costs.
func (s *benchServe) measure(b *testing.B, op func()) {
	usage, err := s.view(b).Usage(s.local.ID)
	must(b, err)
	before := s.cost(b)
	writer, hub := held(&s.writer), held(&s.hub)
	for b.Loop() {
		op()
	}
	b.StopTimer()
	w, h := writer(), hub()
	after := s.cost(b)
	n := float64(b.N)
	loads := float64(after.loads-before.loads) / n
	b.ReportMetric(loads, "page-loads/op")
	b.ReportMetric(loads*float64(usage.StateBytes), "db-read-B/op")
	b.ReportMetric(float64(after.written-before.written)/n, "db-write-B/op")
	b.ReportMetric(float64(after.decodes-before.decodes)/n, "decodes/op")
	b.ReportMetric(float64(after.decoded-before.decoded)/n, "decoder-B/op")
	b.ReportMetric(w.Seconds()*1000/n, "writer-held-ms/op")
	b.ReportMetric(h.Seconds()*1000/n, "hub-held-ms/op")
}

func (s *benchServe) view(b *testing.B) *page.View {
	b.Helper()
	s.writer.Lock()
	defer s.writer.Unlock()
	v, err := s.owner.Read(b.Context(), id(1))
	must(b, err)
	return v
}

// benchSize reports stored state beside the blocks a reader can see.
func benchSize(b *testing.B, s *benchServe) {
	v := s.view(b)
	usage, err := v.Usage(s.local.ID)
	must(b, err)
	live := object{}
	for id, block := range v.Content["blocks"].(object) {
		if block.(object)["deleted"] == nil {
			live[id] = block
		}
	}
	raw, err := json.Marshal(live)
	must(b, err)
	file, _, err := s.owner.Store.DatabaseBytes(b.Context())
	must(b, err)
	db, err := sql.Open("sqlite", filepath.Join(s.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(b, err)
	defer db.Close()
	var records int
	must(b, db.QueryRowContext(b.Context(), "SELECT count(*) FROM receipts WHERE page=?", id(1)).Scan(&records))
	for b.Loop() {
	}
	b.ReportMetric(0, "ns/op")
	b.ReportMetric(float64(records), "records")
	b.ReportMetric(float64(usage.StateBytes), "stored-B")
	b.ReportMetric(float64(len(raw)), "live-B")
	b.ReportMetric(float64(usage.StateBytes)/float64(len(raw)), "stored/live")
	b.ReportMetric(float64(file), "db-file-B")
}

// benchFold reads a page that has no stored copy, and makes one it cannot keep.
func benchFold(b *testing.B, s *benchServe) {
	db, err := sql.Open("sqlite", filepath.Join(s.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(b, err)
	_, err = db.ExecContext(b.Context(), "DELETE FROM page_views; CREATE TRIGGER no_copy AFTER INSERT ON page_views BEGIN DELETE FROM page_views; END")
	must(b, err)
	must(b, db.Close())
	benchRestart(b, s)
}

// benchRestart reads through a decoder that remembers nothing, as the first
// read of a page after a start does.
func benchRestart(b *testing.B, s *benchServe) {
	s.measure(b, func() {
		s.writer.Lock()
		defer s.writer.Unlock()
		decoder, err := colabdecoder.NewOwner(s.program)
		must(b, err)
		must(b, decoder.SetDeadline(time.Minute))
		first := page.Owner{Store: s.owner.Store, Key: s.owner.Key, Decoder: decoder}
		_, err = first.Read(b.Context(), id(1))
		must(b, err)
	})
}

// benchRead reads a page nobody changed since the last read.
func benchRead(b *testing.B, s *benchServe) {
	s.measure(b, func() { s.view(b) })
}

func benchOpen(b *testing.B, s *benchServe) {
	s.measure(b, func() {
		c := s.dial(b, 4)
		c.SetReadLimit(1 << 20)
		s.send(b, c, "hello", object{"device": id(4), "membershipRevision": "0", "cursors": []any{}})
		for {
			_, raw, err := c.Read(b.Context())
			must(b, err)
			var got object
			must(b, json.Unmarshal(raw, &got))
			if got["type"] == "error" {
				b.Fatal(got)
			}
			s.send(b, c, "ack", object{"cursors": []any{}})
			if got["type"] == "catchup" && got["more"] == false {
				break
			}
		}
		c.CloseNow()
	})
}

func benchEdit(b *testing.B, s *benchServe) {
	c := s.dial(b, 4)
	n := 0
	s.measure(b, func() {
		n++
		s.send(b, c, "blocks", object{"operationId": id(90000 + n), "ops": []any{object{"op": "insert", "type": "paragraph", "id": id(80000 + n), "text": "One more line."}}})
		if got := receive(b, c, "blocksresult"); got["state"] != "committed" {
			b.Fatal(got)
		}
	})
}

// benchAnswer is an owner tab's answer to a question as the serve sees it: the
// append, then one small request behind it, which waits for the answer's work.
func benchAnswer(b *testing.B, s *benchServe) {
	c := s.dial(b, 4)
	snap, err := s.owner.Store.Snapshot(b.Context(), s.owner.Key, id(1))
	must(b, err)
	answers := s.answers(b)
	var previous [32]byte
	var receipts time.Duration
	seq := 0
	s.measure(b, func() {
		// Past the prepared ones an answer is one the page already has.
		body := answers[seq%len(answers)]
		seq++
		obj, err := colabmodel.SealObject(colabmodel.ObjectContext{Space: s.Space(), Page: id(1), Epoch: "1", Kind: "update", Namespace: "own", AuthorDevice: id(4), MembershipRevision: number(snap.Authority.Head.Revision), StreamSeq: fmt.Sprint(seq), PrevHash: previous}, snap.Secret, [32]byte{4}, body)
		must(b, err)
		previous, err = obj.Hash()
		must(b, err)
		sent := time.Now()
		s.send(b, c, "append", object{"streamId": id(4), "seq": fmt.Sprint(seq), "envelopeHash": encode(previous[:]), "envelope": encode(obj.Bytes())})
		receive(b, c, "receipt")
		receipts += time.Since(sent)
		s.send(b, c, "savestatus", object{"operationId": id(99)})
		receive(b, c, "saveresult")
	})
	b.ReportMetric(receipts.Seconds()*1000/float64(b.N), "receipt-ms/op")
	states, err := s.owner.QuestionStates(b.Context(), s.view(b), false)
	must(b, err)
	if raw := wire(b, states); !bytes.Contains(raw, []byte(`"answered"`)) {
		b.Fatalf("no answer is recorded: %.400s", raw)
	}
}

// answers encodes what a tab sends for a few answers, one after the other.
func (s *benchServe) answers(b *testing.B) [][]byte {
	b.Helper()
	var updates [][]byte
	for n := range 14 {
		record := func(kind string, fields object) object {
			value := object{"version": 1, "kind": kind, "spaceId": s.Space(), "pageId": id(1), "epoch": "1", "senderDevice": id(4), "revision": "1", "deleted": false, "deviceName": "Laptop", "at": fmt.Sprint(n + 2)}
			maps.Copy(value, fields)
			return value
		}
		raw := wire(b, []page.Record{
			{Root: "threads", Key: id(41000+n) + ":1", Value: record("thread", object{"threadId": id(41000 + n), "anchor": nil, "resolved": false})},
			{Root: "messages", Key: id(40000+n) + ":1", Value: record("comment", object{"messageId": id(40000 + n), "thread": object{"writer": id(4), "id": id(41000 + n)}, "questionId": id(20000 + n%benchQuestions), "body": fmt.Sprint("answer ", n)})},
		})
		decoded, err := s.owner.Decoder.Decode(colabdecoder.Batch{Namespace: "own", Updates: updates, Records: raw}, nil)
		must(b, err)
		updates = append(updates, decoded.Merged)
	}
	return updates
}

// benchImageChecks is the serve's part of minting every image once, as one
// batch does: Remote's own work is not in it.
func benchImageChecks(b *testing.B, s *benchServe) {
	selectors := s.view(b).AttachmentSelectors("")
	if len(selectors) != benchImages {
		b.Fatalf("%d images, want %d", len(selectors), benchImages)
	}
	s.measure(b, func() {
		p := &peer{server: s.Server}
		must(b, json.Unmarshal([]byte(device(b, 4).Get("Tmt-Device-Context")), &p.device))
		reference := p.objectReference(scope{s.Space(), id(1), "1"})
		for _, selector := range selectors {
			_, check, err := reference(b.Context(), selector)
			must(b, err)
			for range mintChecks {
				must(b, check(b.Context()))
			}
		}
	})
}

// benchFixture builds one page, or reuses it from TMT_COLAB_BENCH_FIXTURES so
// that two builds are measured on the same bytes.
func benchFixture(b *testing.B, spec benchPage) string {
	b.Helper()
	parent := os.Getenv("TMT_COLAB_BENCH_FIXTURES")
	if parent == "" {
		parent = b.TempDir()
	}
	root := filepath.Join(parent, spec.name)
	if _, err := os.Stat(root); err == nil {
		return root
	}
	work, err := os.MkdirTemp("/tmp", "cb-")
	must(b, err)
	defer os.RemoveAll(work)
	buildBench(b, work, func(b *testing.B, s *benchServe) {
		s.manage(b, "page.create", object{"pageId": id(1), "title": "Path", "pageType": "blocks", "source": ""})
		s.fill(b, spec)
	})
	copyRoot(b, work, root)
	return root
}

// buildBench fills a new space in a sub-benchmark of its own, which closes the
// serve. A -bench pattern that leaves out "build" would keep an empty page.
func buildBench(b *testing.B, work string, fill func(*testing.B, *benchServe)) {
	b.Helper()
	built := false
	b.Run("build", func(b *testing.B) {
		s := serveBench(b, work)
		s.register(b, 4)
		fill(b, s)
		built = true
		for b.Loop() {
		}
	})
	if !built {
		b.Fatal("the pages are not built: include build in the -bench pattern")
	}
}

// copyRoot copies a closed serve's private files, not its sockets.
func copyRoot(b testing.TB, from, to string) {
	b.Helper()
	must(b, os.MkdirAll(filepath.Join(to, "colab"), 0o700))
	entries, err := os.ReadDir(filepath.Join(from, "colab"))
	must(b, err)
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			raw, err := os.ReadFile(filepath.Join(from, "colab", entry.Name()))
			must(b, err)
			must(b, os.WriteFile(filepath.Join(to, "colab", entry.Name()), raw, 0o600))
		}
	}
}

// fill writes the page as an agent does: inserts, whole-text rewrites and
// deletes in batches, with the owner's compaction every third batch.
func (s *benchServe) fill(b *testing.B, spec benchPage) {
	random := rand.New(rand.NewSource(1))
	var words []string
	for range 600 {
		words = append(words, fmt.Sprintf("%x", random.Int63n(1<<(8+random.Intn(28)))))
	}
	prose := func() string {
		var text strings.Builder
		for text.Len() < spec.bytes {
			text.WriteString(words[random.Intn(len(words))] + " ")
		}
		return text.String()
	}
	batches := 0
	write := func(ops []any, files *colabmodel.DocumentAttachmentChange) {
		b.Helper()
		batches++
		v, err := s.owner.Read(b.Context(), id(1))
		must(b, err)
		f := frame{Type: "blocks", Ops: wire(b, ops)}
		if files != nil {
			f.Attachments = wire(b, files)
		}
		edit, err := structuredEdit(f)
		must(b, err)
		attribute(edit.Structured, s.local.ID)
		edit.Receipt = &colabschema.BlockReceipt{}
		pub, err := s.owner.PrepareContent(b.Context(), v, s.local, id(1000+batches), edit)
		must(b, err)
		_, _, err = s.owner.Commit(b.Context(), pub)
		must(b, err)
		if batches%3 == 0 {
			v, err = s.owner.Read(b.Context(), id(1))
			must(b, err)
			_, err = s.owner.Compact(b.Context(), v, s.local, s.local.ID)
			must(b, err)
		}
	}
	each := func(n, size int, op func(int) any) {
		var ops []any
		for i := range n {
			if ops = append(ops, op(i)); len(ops) == size || i == n-1 {
				write(ops, nil)
				ops = nil
			}
		}
	}
	text := make([]string, spec.blocks)
	each(spec.blocks, 80, func(i int) any {
		text[i] = prose()
		return object{"op": "insert", "type": "paragraph", "id": id(10000 + i), "text": text[i]}
	})
	for range spec.rewrites {
		each(spec.blocks, 80, func(i int) any {
			old := text[i]
			text[i] = prose()
			return object{"op": "text", "id": id(10000 + i), "base": old, "set": text[i]}
		})
	}
	each(spec.deleted, 250, func(i int) any { return object{"op": "delete", "id": id(10000 + i)} })
	each(benchQuestions, benchQuestions, func(i int) any {
		return object{"op": "insert", "type": "question", "id": id(20000 + i), "text": "Which one?", "props": object{"kind": "single", "description": "Pick one.", "choices": []any{"a", "b"}}}
	})
	each(2, 2, func(i int) any {
		return object{"op": "insert", "type": "mockup", "id": id(21000 + i), "props": object{"system": "tmt-gui", "markup": `<tmt-ui-card heading="Preview"></tmt-ui-card>`}}
	})
	files, ops := s.images(b)
	write(ops, &files)
}

// images publishes each image's creation proof, then returns the list change
// and the blocks that show them. Their bytes never existed.
func (s *benchServe) images(b *testing.B) (colabmodel.DocumentAttachmentChange, []any) {
	b.Helper()
	var change colabmodel.DocumentAttachmentChange
	var records []page.Record
	var ops []any
	v, err := s.owner.Read(b.Context(), id(1))
	must(b, err)
	_, head := v.ReadHead()
	for i := range benchImages {
		d := colabmodel.AttachmentDescriptor{Version: 1, AttachmentID: id(30000 + i), Space: s.Space(), Page: id(1), Epoch: "1", Namespace: "content",
			ObjectID: strings.Repeat("a", 64), AuthorDevice: s.local.ID, MembershipRevision: head.Revision,
			Source:       colabmodel.AttachmentSource{Kind: "document", SourceDigest: fmt.Sprintf("%x", sha256.Sum256(nil))},
			EnvelopeHash: strings.Repeat("c", 64), Signature: encode(bytes.Repeat([]byte{1}, 64)), PayloadSHA256: strings.Repeat("d", 64), PayloadBytes: "10", PlaintextBytes: "5", Filename: "a.png", MediaType: "image/png"}
		hash, err := d.Hash()
		must(b, err)
		proof := colabmodel.AttachmentPublication{Version: 1, Kind: "attachment-publication", SpaceID: d.Space, PageID: d.Page, Epoch: d.Epoch, SenderDevice: d.AuthorDevice, MembershipRevision: d.MembershipRevision, AttachmentID: d.AttachmentID, DescriptorHash: fmt.Sprintf("%x", hash), Source: d.Source, BaseRevision: v.Revision}
		var value object
		must(b, json.Unmarshal(wire(b, proof), &value))
		records = append(records, page.Record{Root: "intents", Key: d.AttachmentID, Value: value})
		change.Set = append(change.Set, d)
		ops = append(ops, object{"op": "insert", "type": "image", "id": id(31000 + i), "props": object{"images": []any{object{"src": "colab-attachment:" + d.AttachmentID}}}})
	}
	pub, err := s.owner.PrepareOwn(b.Context(), v, s.local, id(999), records)
	must(b, err)
	_, _, err = s.owner.Commit(b.Context(), pub)
	must(b, err)
	return change, ops
}
