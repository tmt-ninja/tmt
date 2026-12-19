package proof

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/reearth/ygo/crdt"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// way is one way to let several people type in one text. Every person types a
// run of letters of their own, each right after the last.
type way interface {
	shown(person int) string
	insert(person, at int, letter string)
	send(person int)    // one change on its way to the owner
	arrive(person int)  // it reaches the owner
	receive(person int) // the next news from the owner
	text() string
	quiet() bool
}

const people = 0x4e00

func letterOf(person, n int) string { return string(rune(people + person*500 + n)) }

// --- today: the whole text with the text it started from, merged by comparing.

type today struct {
	page string
	all  []*todayTab
}
type todayTab struct {
	base, local string
	flight      *[2]string // base, set
	up          bool
	held        *string
	news        []todayNews
}
type todayNews struct {
	text string
	mine bool
}

func (w *today) shown(p int) string { return w.all[p].local }
func (w *today) insert(p, at int, letter string) {
	r := []rune(w.all[p].local)
	w.all[p].local = string(r[:at]) + letter + string(r[at:])
}
func (w *today) send(p int) {
	if t := w.all[p]; t.flight == nil && t.local != t.base {
		t.flight, t.up = &[2]string{t.base, t.local}, true
	}
}
func (w *today) arrive(p int) {
	if t := w.all[p]; t.up {
		t.up = false
		w.page, _ = colabschema.MergeText(t.flight[0], w.page, t.flight[1], true)
		for i, o := range w.all {
			o.news = append(o.news, todayNews{w.page, i == p})
		}
	}
}

// receive is BlockTextSync (block-text-sync.ts): news waits while a change is
// on its way, then is merged from the text that was sent.
func (w *today) receive(p int) {
	t := w.all[p]
	if len(t.news) == 0 {
		return
	}
	n := t.news[0]
	t.news = t.news[1:]
	from := t.base
	switch {
	case n.mine:
		from = t.flight[1]
		t.flight = nil
	case t.flight != nil:
		t.held = &n.text
		return
	}
	t.held = nil
	if t.local == from {
		t.local = n.text
	} else {
		t.local, _ = colabschema.MergeText(from, n.text, t.local, true)
	}
	t.base = n.text
}
func (w *today) text() string { return w.page }
func (w *today) quiet() bool {
	for _, t := range w.all {
		if t.flight != nil || t.local != t.base || len(t.news) > 0 {
			return false
		}
	}
	return true
}

// --- Yjs: every tab and the owner hold a document and exchange its updates.

type yjs struct {
	page *crdt.Doc
	all  []*yjsTab
}
type yjsTab struct {
	doc   *crdt.Doc
	sent  crdt.StateVector
	wait  []byte
	up    bool
	typed bool // since the last change was sent
	news  []yjsNews
}
type yjsNews struct {
	update []byte
	mine   bool
}

func yjsText(d *crdt.Doc) string  { return d.GetText("t").ToString() }
func (w *yjs) shown(p int) string { return yjsText(w.all[p].doc) }
func (w *yjs) insert(p, at int, letter string) {
	d := w.all[p].doc
	w.all[p].typed = true
	t := d.GetText("t")
	d.Transact(func(tx *crdt.Transaction) { t.Insert(tx, at, letter, nil) })
}
func (w *yjs) send(p int) {
	t := w.all[p]
	if t.wait != nil || !t.typed {
		return
	}
	t.typed = false
	t.wait, t.up = crdt.EncodeStateAsUpdateV1(t.doc, t.sent), true
	t.sent = t.doc.StateVector()
}
func (w *yjs) arrive(p int) {
	if t := w.all[p]; t.up {
		t.up = false
		if err := crdt.ApplyUpdateV1(w.page, t.wait, nil); err != nil {
			panic(err)
		}
		for i, o := range w.all {
			o.news = append(o.news, yjsNews{t.wait, i == p})
		}
	}
}
func (w *yjs) receive(p int) {
	t := w.all[p]
	if len(t.news) == 0 {
		return
	}
	n := t.news[0]
	t.news = t.news[1:]
	if n.mine {
		t.wait = nil
	} else if err := crdt.ApplyUpdateV1(t.doc, n.update, nil); err != nil {
		panic(err)
	}
}
func (w *yjs) text() string { return yjsText(w.page) }
func (w *yjs) quiet() bool {
	for _, t := range w.all {
		if t.wait != nil || t.typed || len(t.news) > 0 {
			return false
		}
	}
	return true
}

// --- ordered changes: the owner and the tabs of the proof.

type ordered struct {
	t    testing.TB
	page *Page
	all  []*tabEnd
}

func (w *ordered) shown(p int) string { return w.all[p].Text(blockID(0)) }
func (w *ordered) insert(p, at int, letter string) {
	w.all[p].Type(Op{ID: blockID(0), Text: Delta{}.add(Step{Keep: at}).add(Step{Insert: letter})})
}
func (w *ordered) send(p int) {
	if e := w.all[p]; !e.Sending() {
		if c, ok := e.Next(); ok {
			e.up = &c
		}
	}
}
func (w *ordered) arrive(p int) {
	if e := w.all[p]; e.up != nil {
		_, err := w.page.Change(w.t.Context(), e.Device, *e.up, 0)
		must(w.t, err)
		e.up = nil
	}
}
func (w *ordered) receive(p int) {
	select {
	case a := <-w.all[p].sub.Out:
		must(w.t, w.all[p].Take(a))
	default:
	}
}
func (w *ordered) text() string {
	view, _ := w.page.View()
	return view[blockID(0)].(object)["text"].(object)["s"].(string)
}
func (w *ordered) quiet() bool {
	for _, e := range w.all {
		if len(e.Pending) > 0 || len(e.sub.Out) > 0 {
			return false
		}
	}
	return true
}

func ways(t testing.TB, seed int64, persons int, start string) map[string]way {
	a := &today{page: start}
	b := &yjs{page: crdt.New(crdt.WithClientID(1))}
	pageText := b.page.GetText("t")
	b.page.Transact(func(tx *crdt.Transaction) { pageText.Insert(tx, 0, start, nil) })
	first := crdt.EncodeStateAsUpdateV1(b.page, nil)
	world := newWorld(t, seed, persons)
	c := &ordered{t: t, page: world.page, all: world.tabs}
	for n := range persons {
		a.all = append(a.all, &todayTab{base: start, local: start})
		d := crdt.New(crdt.WithClientID(crdt.ClientID(100 + n)))
		must(t, crdt.ApplyUpdateV1(d, first, nil))
		b.all = append(b.all, &yjsTab{doc: d, sent: d.StateVector()})
		world.join(c.all[n])
	}
	return map[string]way{"today": a, "yjs": b, "ordered": c}
}

type score struct{ runs, broken, pieces, lost, twice, differ int }

// typeTogether plays one trace: everyone starts at one place and types on.
func typeTogether(w way, seed int64, persons, letters, lag int, s *score) {
	r := rand.New(rand.NewSource(seed))
	typed := make([]int, persons)
	for left := persons * letters; left > 0; {
		p := r.Intn(persons)
		switch n := r.Intn(3 + 3*lag); {
		case n < 1+2*lag:
			if typed[p] == letters {
				continue
			}
			shown := []rune(w.shown(p))
			at := 5
			if typed[p] > 0 {
				last := []rune(letterOf(p, typed[p]-1))[0]
				for at = len(shown); at > 0 && shown[at-1] != last; at-- {
				}
			}
			w.insert(p, at, letterOf(p, typed[p]))
			typed[p]++
			left--
		case n == 1+2*lag:
			w.send(p)
		case n < 3+2*lag:
			w.arrive(p)
		default:
			w.receive(p)
		}
	}
	for range 1000 {
		for p := range persons {
			w.receive(p)
			w.send(p)
			w.arrive(p)
		}
		if w.quiet() {
			break
		}
	}
	text := w.text()
	for p := range persons {
		s.runs++
		if w.shown(p) != text {
			s.differ++
		}
		pieces, previous := 0, rune(0)
		for _, c := range text {
			mine := c >= rune(people+p*500) && c < rune(people+p*500+500)
			if mine && (pieces == 0 || c != previous+1) {
				pieces++
			} else if mine {
				previous = c
				continue
			}
			if mine {
				previous = c
			} else {
				previous = 0
			}
		}
		if pieces > 1 {
			s.broken++
		}
		s.pieces += pieces
		for n := range letters {
			switch strings.Count(text, letterOf(p, n)) {
			case 0:
				s.lost++
			case 1:
			default:
				s.twice++
			}
		}
	}
}

func TestPeopleTypeAtOnePlace(t *testing.T) {
	for _, c := range []struct{ persons, lag int }{{1, 2}, {2, 0}, {2, 2}, {2, 8}, {5, 2}} {
		total := map[string]*score{"today": {}, "yjs": {}, "ordered": {}}
		for seed := range int64(50) {
			for name, w := range ways(t, seed, c.persons, "Start.") {
				typeTogether(w, seed, c.persons, 40, c.lag, total[name])
			}
		}
		for _, name := range []string{"today", "yjs", "ordered"} {
			s := total[name]
			t.Logf("%d people, lag %d, %-8s of %4d runs of 40 letters %4d are broken up, %5.1f pieces each; lost %d, twice %d, other text at the end %d", c.persons, c.lag, name+":", s.runs, s.broken, float64(s.pieces)/float64(s.runs), s.lost, s.twice, s.differ)
		}
	}
}
