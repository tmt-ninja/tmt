package page

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	v2 "encoding/json/v2"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"os"
	"reflect"
	"testing"
)

func readVector(t *testing.T, name string, v any) {
	t.Helper()
	raw, err := os.ReadFile(vectors + name + ".json")
	check(t, err)
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	check(t, d.Decode(v))
}
func TestQuestionAnswers(t *testing.T) {
	var v struct {
		Cases []struct {
			Name                   string
			Registry, Expected     []any
			Threads                []Thread
			Pending, DeviceWriters []string
		}
	}
	readVector(t, "question-answers-v1", &v)
	if len(v.Cases) != 13 {
		t.Fatal(len(v.Cases))
	}
	for _, r := range v.Cases {
		devices := map[string]bool{}
		for _, s := range r.DeviceWriters {
			devices[s] = true
		}
		got, pending := (Conversations{Threads: r.Threads}).Questions(r.Registry, devices)
		if !reflect.DeepEqual(got, r.Expected) || !reflect.DeepEqual(pending, r.Pending) {
			t.Errorf("%s %v", r.Name, pending)
		}
	}
}
func TestQuestionFormBoundToFirstAnswer(t *testing.T) {
	f := setup(t)
	v := f.read(t)
	key := colabstore.AnswerKey{Writer: f.local.ID, Message: id(12)}
	first := `[1,"Which day?","short",[]]`
	second := `[2,2,"Which day?","short",[]]`
	save := func(raw string) map[colabstore.AnswerKey]*string {
		result, err := f.Store.AnswerForms(t.Context(), f.Key, id(1), v.Revision, map[colabstore.AnswerKey]*string{key: &raw})
		check(t, err)
		return result
	}
	save(first)
	recorded := save(second)
	if *recorded[key] != first {
		t.Fatal("rebound an earlier answer")
	}
	answer := Comment{Writer: key.Writer, Id: key.Message, QuestionID: id(9), Sequence: "1", Revision: "1", Body: "Answer to “Which day?”: Friday\nPage: Release date\n@question-author"}
	c := Conversations{Threads: []Thread{{Comments: []Comment{answer}}}}
	project := func(form string) Object {
		rows, _, err := c.questionRows([]any{Object{"id": id(9), "state": "open"}}, map[string]bool{key.Writer: true}, map[string]*string{id(9): &form}, recorded)
		check(t, err)
		return object(rows[0])
	}
	if q := project(first); q["answer"] != "Friday" || q["state"] != "answered" {
		t.Fatal(q)
	}
	if q := project(second); q["answer"] != nil || q["state"] != "open" || object(q["earlierAnswer"])["answer"] != "Friday" {
		t.Fatal(q)
	}
	if got := (Form{Round: 2, Prompt: "Which day?"}).selection(answer.Body); got != answer.Body {
		t.Fatal("removed an unrelated prefix")
	}
	f.write(t, f.local, 35, "new", nil)
	if _, err := f.Store.AnswerForms(t.Context(), f.Key, id(1), v.Revision, map[colabstore.AnswerKey]*string{key: &second}); err != colabstore.ErrConflict {
		t.Fatalf("stale binding: %v", err)
	}
}

func TestDiscussionStatus(t *testing.T) {
	var v struct {
		StatusCases []struct {
			Name     string
			Thread   Object
			Actions  []Object
			Expected struct {
				Resolved bool
				Status   Object
			}
		}
	}
	readVector(t, "discussion-v1", &v)
	if len(v.StatusCases) != 13 {
		t.Fatal(len(v.StatusCases))
	}
	for _, r := range v.StatusCases {
		th := Thread{Id: str(r.Thread["threadId"]), Writer: str(r.Thread["senderDevice"]), Anchor: anchor(r.Thread["anchor"]), Resolved: r.Thread["resolved"] == true, Deleted: r.Thread["deleted"] == true}
		resolve(&th, r.Actions, nil)
		got, _ := th.Status["ref"].(Reference)
		depth, _ := th.Status["depth"].(int)
		if th.Resolved != r.Expected.Resolved || got != ref(r.Expected.Status) || depth != int(integer(strNumber(r.Expected.Status["depth"]))) {
			t.Errorf("%s %v %v", r.Name, got, depth)
		}
	}
}
func strNumber(v any) string { n, _ := v.(json.Number); return string(n) }
func exact(t *testing.T, name string, raw []byte, want string) {
	t.Helper()
	if string(raw) == want {
		return
	}
	i := 0
	for i < min(len(raw), len(want)) && raw[i] == want[i] {
		i++
	}
	t.Errorf("%s differs at %d: got %.110q want %.110q", name, i, raw[i:], want[i:])
}
func TestExport(t *testing.T) {
	var v struct {
		Input struct {
			SpaceID, PageID, Title, Epoch, Source string
			OriginalAuthor, PublisherAgent        string
			ExportedAtMs                          uint64
			CreationRecipient                     Object
			Attachments                           []ExportAttachment
			AttachmentBytes                       map[string]string
			MembershipHead                        colabmodel.PublicationHead
			Own                                   map[string]Object
			SigningKeys                           map[string]string
		}
		ConversationsJSON, ConversationsMarkdown string
		ManifestUtf8, ManifestWorkUtf8, WorkJSON string
		Work                                     Object
	}
	readVector(t, "export-v1", &v)
	in := v.Input
	c := Conversations{Format: "tmt-colab-conversations", Version: 1, SpaceID: in.SpaceID, PageID: in.PageID, Title: in.Title, Epoch: in.Epoch, MembershipHead: in.MembershipHead}
	keys := map[string][32]byte{}
	for k, s := range in.SigningKeys {
		b, err := hex.DecodeString(s)
		check(t, err)
		keys[k] = [32]byte(b)
	}
	c.project(in.Own, keys, nil)
	raw, err := v2.Marshal(c)
	check(t, err)
	exact(t, "conversations", raw, v.ConversationsJSON)
	exact(t, "markdown", []byte(c.Markdown()), v.ConversationsMarkdown)
	meta := Object{"title": in.Title, "originalAuthor": in.OriginalAuthor, "publisherAgent": in.PublisherAgent, "creationRecipient": in.CreationRecipient}
	content := Object{"html": in.Source, "meta": meta}
	assets := ExportAssets{Attachments: in.Attachments, Bytes: map[string][]byte{}}
	for path, data := range in.AttachmentBytes {
		decoded, ok := colabmodel.Binary(data, 64<<20)
		if !ok {
			t.Fatal(path)
		}
		assets.Bytes[path] = decoded
	}
	bundle, err := capture(content, c, in.ExportedAtMs, assets)
	check(t, err)
	exact(t, "manifest", bundle.File("manifest.json"), v.ManifestUtf8)
	meta["work"] = v.Work
	bundle, err = capture(content, c, in.ExportedAtMs, assets)
	check(t, err)
	exact(t, "work", bundle.File("work.json"), v.WorkJSON)
	exact(t, "work manifest", bundle.File("manifest.json"), v.ManifestWorkUtf8)
}

func TestQuestionForms(t *testing.T) {
	var forms []struct {
		Form   json.RawMessage
		SHA256 string
	}
	readVector(t, "question-form-v1", &forms)
	if len(forms) != 9 {
		t.Fatal(len(forms))
	}
	for _, r := range forms {
		f, err := ParseForm(r.Form)
		check(t, err)
		raw, err := f.Encode()
		check(t, err)
		if sha(raw) != r.SHA256 {
			t.Fatalf("form %s", raw)
		}
	}
	var cases []struct {
		Name              string
		Legacy            bool
		AtUpgrade, AtSend *string
		Current           []*string
		Answered          []bool
	}
	readVector(t, "question-form-lifecycle-v1", &cases)
	if len(cases) != 4 {
		t.Fatal(len(cases))
	}
	for _, r := range cases {
		recorded := r.AtSend
		if r.Legacy {
			recorded = r.AtUpgrade
		}
		for i, current := range r.Current {
			if FormApplies(recorded, current) != r.Answered[i] {
				t.Fatal(r.Name)
			}
		}
	}
}
func TestBlocksHTMLExportBoundary(t *testing.T) {
	var v struct {
		Cases []struct {
			Name, HTML string
			Blocks     Object
		}
	}
	readVector(t, "blocks-html-v1", &v)
	if len(v.Cases) != 18 {
		t.Fatal(len(v.Cases))
	}
	for _, r := range v.Cases {
		t.Run(r.Name, func(t *testing.T) {
			if _, err := BlockForms(r.Blocks); err != nil {
				t.Fatal(err)
			}
			raw, err := v2.Marshal(r.Blocks, v2.Deterministic(true))
			check(t, err)
			content := Object{"html": "legacy", "meta": Object{"pageType": "blocks", "convertedAt": json.Number("1")}, "blocks": r.Blocks}
			// GUI owns rendering. Verify the exact canonical input and separation of
			// the frozen rendered bytes from the legacy source, including empty pages.
			assets := ExportAssets{RenderBlocks: func(input []byte) ([]byte, error) {
				if !bytes.Equal(input, raw) {
					t.Fatal("renderer input")
				}
				return []byte(r.HTML), nil
			}}
			b, err := capture(content, Conversations{}, 0, assets)
			check(t, err)
			exact(t, "rendered", b.File("page.html"), r.HTML)
			exact(t, "legacy", b.File("legacy.html"), "legacy")
			exact(t, "blocks", b.File("blocks.json"), string(raw))
			var m manifest
			check(t, json.Unmarshal(b.File("manifest.json"), &m))
			if m.Files[1].DerivedFrom != "blocks.json" || m.Files[1].Sha256 != sha([]byte(r.HTML)) {
				t.Fatal("derived file")
			}
		})
	}
}

func TestAuthenticatedFoldVectors(t *testing.T) {
	type stored struct{ Seq, EnvelopeHash, Envelope string }
	var v struct {
		SpaceID, PageID, Epoch, OwnerKey, EpochSecret string
		Logs                                          map[string][]string
		Chains                                        []struct{ DeviceID, Chain string }
		Cases                                         []struct {
			Name, Log, Expect string
			Frames            []struct {
				StreamID, Namespace string
				Checkpoint, Anchor  *stored
			}
		}
	}
	readVector(t, "fold-v1", &v)
	if len(v.Cases) != 18 {
		t.Fatal(len(v.Cases))
	}
	decode := func(s string) []byte {
		raw, ok := colabmodel.Binary(s, 1<<20)
		if !ok {
			t.Fatal("bad vector encoding")
		}
		return raw
	}
	owner := [32]byte(decode(v.OwnerKey))
	devices := map[string]*colabmodel.CertificateChain{}
	for _, row := range v.Chains {
		chain, err := colabmodel.ParseCertificateChain(decode(row.Chain))
		check(t, err)
		devices[row.DeviceID] = chain
	}
	for _, row := range v.Cases {
		t.Run(row.Name, func(t *testing.T) {
			var log [][]byte
			for _, s := range v.Logs[row.Log] {
				log = append(log, decode(s))
			}
			first, err := colabmodel.ParseStatementJSON(log[0])
			check(t, err)
			genesis, err := first.VerifyNext(v.SpaceID, owner, nil)
			check(t, err)
			verified, err := colabmodel.VerifyLog(v.SpaceID, owner, genesis.Head.OwnerMember, log)
			check(t, err)
			a, err := verified.Fold(v.PageID)
			check(t, err)
			a.Policy.Epoch = integer(v.Epoch)
			p := &colabstore.PageSnapshot{Authority: a, Devices: devices, Secret: [32]byte(decode(v.EpochSecret)), Streams: map[string]*colabstore.PageStream{}}
			var folds []colabstore.Envelope
			for _, f := range row.Frames {
				if p.Streams[f.StreamID] == nil {
					p.Streams[f.StreamID] = &colabstore.PageStream{Anchors: map[uint64]colabstore.Envelope{}}
				}
				for _, r := range []*stored{f.Anchor, f.Checkpoint} {
					if r == nil {
						continue
					}
					o, err := colabmodel.ParseObjectJSON(decode(r.Envelope))
					check(t, err)
					e, err := entry(o, f.StreamID)
					check(t, err)
					e.Sequence = integer(r.Seq)
					e.Hash = [32]byte(decode(r.EnvelopeHash))
					e.Namespace = colabstore.Namespace(f.Namespace)
					if r == f.Anchor {
						p.Streams[f.StreamID].Anchors[e.Sequence] = e
					} else {
						folds = append(folds, e)
					}
				}
			}
			if len(folds) == 0 {
				t.Fatal("missing fold")
			}
			for _, e := range folds {
				if _, _, err = openEntry(p, e, true); err != nil {
					break
				}
			}
			if (err == nil) != (row.Expect == "admit") {
				t.Fatalf("want %s, got %v", row.Expect, err)
			}
		})
	}
}

func TestExportPublicationOrder(t *testing.T) {
	b, err := capture(Object{"html": "hello", "meta": Object{}}, Conversations{}, 1, ExportAssets{Standalone: func(source []byte) ([]byte, error) { return append(source, '!'), nil }})
	check(t, err)
	var names []string
	for _, f := range b.Files() {
		names = append(names, f.Name)
	}
	if !reflect.DeepEqual(names, []string{"page.html", "page.standalone.html", "conversations.json", "conversations.md", "manifest.json"}) || string(b.File("page.standalone.html")) != "hello!" {
		t.Fatal(names)
	}
	var manifest struct{ Files []FileInfo }
	check(t, json.Unmarshal(b.File("manifest.json"), &manifest))
	if len(manifest.Files) != 4 || manifest.Files[1].DerivedFrom != "page.html" {
		t.Fatal(manifest)
	}
}

func TestResourceIdentities(t *testing.T) {
	var v struct {
		Space, Page, Base string
		Cases             []struct{ Name, Authored, Key string }
	}
	readVector(t, "resource-keys-v1", &v)
	c := Conversations{SpaceID: v.Space, PageID: v.Page}
	if len(v.Cases) == 0 {
		t.Fatal("missing vector cases")
	}
	for _, tc := range v.Cases {
		if got := c.destination(v.Base, tc.Authored); got.Key != tc.Key {
			t.Errorf("%s got %+v want %s", tc.Name, got, tc.Key)
		}
	}
	for _, old := range []string{"/p/W-116", "/colab/p/W-116"} {
		current := c.destination(v.Base, "/page/W-116")
		if current.Key == "" || current.Title != "/page/W-116" || current.Key != c.destination(v.Base, old).Key {
			t.Errorf("resource changed for %s: %+v", old, current)
		}
	}
	for _, bad := range []string{"/page/settings", "/page/W-01", "http://example.org/", "http://127.1:2217/", "https://user:secret@example.org/", "/p/12345678#anchor=", "//example.org/p/12345678", "https://example.org:65536/", "/p/W-0", "/colab/p/W-01"} {
		if r := c.destination(v.Base, bad); r.Key != "" {
			t.Errorf("admitted %s", bad)
		}
	}
}

func TestCurrentResourceIndex(t *testing.T) {
	issue := "https://github.com/example/project/issues/12"
	guide := "https://example.org/guide"
	c := Conversations{Threads: []Thread{
		{Writer: "a", Id: "t", Comments: []Comment{{Id: "c", Writer: "a", At: "3", Body: "[Issue](" + issue + ") `https://code.example`\n~~~\nhttps://fence.example\n~~~"}, {Deleted: true, Body: "https://deleted.example"}}},
		{Writer: "b", Id: "b", Comments: []Comment{{Writer: "b", Id: "d", At: "1", Body: issue}, {Writer: "b", Id: "e", At: "2", Body: "> " + guide}}},
	}}
	rows := c.resources("", nil)
	if len(rows) != 2 || rows[0].Title != "Issue" || rows[0].Group != "github" || rows[0].First.RecordKey != "comment:b:d" || !rows[0].First.Chat || rows[0].Latest.Chat || rows[1].Title != guide {
		t.Fatalf("%+v", rows)
	}
	key := rows[0].Key
	overrides := Object{key: Object{"removed": true}}
	if got := c.resources("", overrides); len(got) != 1 || got[0].Title != guide {
		t.Fatal(got)
	}
	overrides[key] = Object{"agentTitle": Object{"value": "Status"}, "title": "Owner"}
	if got := c.resources("", overrides); got[0].Title != "Owner" {
		t.Fatal(got)
	}
}
