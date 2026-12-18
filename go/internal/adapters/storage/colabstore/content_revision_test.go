package colabstore

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// The browser computes both tokens itself, so they are held to one corpus.
func TestPageAndContentRevisionsMatchTheSharedVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/attachment-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var corpus struct {
		ReferenceRevisions []struct {
			Name, Space, Page, Writer, Token, ContentToken, HeadHash string
			Entries                                                  []struct {
				Kind, Namespace, EnvelopeHash string
				Seq                           uint64 `json:"seq,string"`
			}
		}
	}
	if err = json.Unmarshal(raw, &corpus); err != nil || len(corpus.ReferenceRevisions) < 3 {
		t.Fatal(err, len(corpus.ReferenceRevisions))
	}
	hash := func(text string) (out [32]byte) {
		b, err := base64.RawURLEncoding.DecodeString(text)
		if err != nil || copy(out[:], b) != 32 {
			t.Fatal(text, err)
		}
		return out
	}
	for _, v := range corpus.ReferenceRevisions {
		a := &colabmodel.Authority{Space: v.Space, Page: v.Page}
		a.PageHead.Revision, a.PageHead.Hash, a.Policy.Epoch = 7, hash(v.HeadHash), 1
		p := &PageSnapshot{Authority: a, Streams: map[string]*PageStream{}}
		for _, e := range v.Entries {
			st := p.Streams[v.Writer]
			if st == nil {
				st = &PageStream{Checkpoints: map[Namespace]Envelope{}}
				p.Streams[v.Writer] = st
			}
			item := Envelope{Namespace: Namespace(e.Namespace), Sequence: e.Seq, Hash: hash(e.EnvelopeHash)}
			if e.Kind == "checkpoint" {
				item.Previous = [32]byte{}
				for i := range item.Previous {
					item.Previous[i] = 3
				}
				st.Checkpoints[item.Namespace] = item
			} else {
				st.Updates = append(st.Updates, item)
			}
		}
		p.Cuts = p.streamCuts()
		page, err := a.Revision(p.Cuts)
		if err != nil || page != v.Token {
			t.Error(v.Name, "page", page, err)
		}
		content, err := p.ContentRevision()
		if err != nil || content != v.ContentToken {
			t.Error(v.Name, "content", content, err)
		}
	}
}
