package page

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

// linkRefusal is the step of openEntry that refuses a case, and a fact that
// tells its reason from the step's others.
type linkRefusal struct {
	step string
	why  func(linkEntry) bool
}

// linkEntry is a refused envelope with its author's chain. Link is what the log
// says about the issuer that the certificate names.
type linkEntry struct {
	a         *pagemodel.Authority
	chain     *pagemodel.CertificateChain
	cert      pagemodel.Certificate
	namespace string
	revision  uint64
	link      pagemodel.Principal
	known     bool
}

func (e linkEntry) writer(namespace string, revision uint64) bool {
	_, err := e.a.Writer(e.chain, e.cert.DeviceID, namespace, revision, nil)
	return err == nil
}

func (e linkEntry) verified() bool {
	return e.known && e.chain.Verify(e.link.Hash, e.cert, e.link.Sign) == nil
}

// cites reports whether the chain names the statement that added its link.
func (e linkEntry) cites() bool {
	raw, err := e.chain.JSON()
	return err == nil && e.known && bytes.Contains(raw, []byte(`"issuerStatement":"`+binary(e.link.Hash[:])+`"`))
}

var linkRefusals = map[string]linkRefusal{
	"viewer link is never an author": {"Writer", func(e linkEntry) bool {
		_, _, err := e.a.LinkReader(e.chain, 1)
		return err == nil && e.link.Role == "viewer"
	}},
	"commenter link: content envelope": {"Writer", func(e linkEntry) bool {
		return e.namespace == "content" && e.writer("own", e.revision)
	}},
	"link that does not cover the page": {"Writer", func(e linkEntry) bool {
		return e.verified() && e.link.Role == "editor" && !slices.Contains(e.link.Pages, e.a.Page)
	}},
	"forged issuer signature": {"Writer", func(e linkEntry) bool {
		return e.cites() && !e.verified()
	}},
	"chain citing another statement": {"Writer", func(e linkEntry) bool {
		return e.known && !e.cites()
	}},
	"chain revision below the link.add revision": {"Writer", func(e linkEntry) bool {
		return e.verified() && e.cert.MembershipRevision == number(e.link.Revision-1)
	}},
	"envelope below its link.add revision": {"Writer", func(e linkEntry) bool {
		return e.revision == e.link.Revision-1 && e.writer("own", e.link.Revision)
	}},
	"member chain claiming link issuance": {"Writer", func(e linkEntry) bool {
		_, member := e.a.Principal("member", e.cert.IssuerID)
		return e.cert.IssuerKind == "link" && !e.known && member
	}},
	"link chain claiming member issuance": {"Writer", func(e linkEntry) bool {
		_, link := e.a.Principal("link", e.cert.IssuerID)
		return e.cert.IssuerKind == "member" && !e.known && link
	}},
	"page no longer link-shared at the envelope's revision": {"Writer", func(e linkEntry) bool {
		return !e.a.Policy.Link && !e.link.Revoked && e.writer("own", e.revision-1)
	}},
	"removed link: envelope beyond the signed cut": {"AdmitsPrefix", func(e linkEntry) bool {
		return e.link.Revoked
	}},
	"removed link: envelope claiming the removal's own revision": {"Writer", func(e linkEntry) bool {
		return e.link.Revoked && e.revision == e.a.Head.Revision && e.writer("own", e.revision-1)
	}},
}

// The browser's Admission and Objects read the same cases (link-author.test.ts).
// openEntry is how a page is read: it needs a snapshot, but no store.
func TestLinkAuthorsMatchCommittedVector(t *testing.T) {
	type envelope struct{ Stream, Namespace, Seq, Previous, Hash, Envelope string }
	var v struct {
		SpaceID, OwnerKey, PageID, Epoch, EpochSecret, OwnerMemberID string
		Logs                                                         map[string][]string
		Chains                                                       map[string]struct{ DeviceID, Chain string }
		Cases                                                        []struct {
			Name, Log, Expect string
			Chains            []string
			Envelopes         []envelope
		}
	}
	raw, err := os.ReadFile(vectors + "link-author-v1.json")
	check(t, err)
	check(t, json.Unmarshal(raw, &v))
	if len(v.Cases) == 0 {
		t.Fatal("no cases")
	}
	decode := func(t *testing.T, text string) []byte {
		t.Helper()
		raw, ok := pagemodel.Binary(text, 1<<20)
		if !ok || len(raw) == 0 {
			t.Fatalf("bad bytes in fixture: %q", text)
		}
		return raw
	}
	owner, secret := [32]byte(decode(t, v.OwnerKey)), [32]byte(decode(t, v.EpochSecret))
	// The file names the owner member's ID, not its keys, which are not the
	// owner's own. The keyring derives all three from the owner seed, which the
	// file's producer line gives as 0x41 x32.
	seed := [32]byte(bytes.Repeat([]byte{0x41}, 32))
	member, err := pagemodel.ManagementMember(seed, v.SpaceID)
	check(t, err)
	if member.ID != v.OwnerMemberID || pagemodel.SigningPublicKey(seed) != owner {
		t.Fatal("the owner seed does not make the file's owner")
	}
	refused := map[string]bool{}
	for _, c := range v.Cases {
		refused[c.Name] = c.Expect == "reject"
	}
	for name := range linkRefusals {
		if !refused[name] {
			t.Errorf("the file has no refused case %q", name)
		}
	}
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if len(c.Chains) == 0 || len(c.Envelopes) == 0 || c.Expect != "admit" && c.Expect != "reject" {
				t.Fatalf("incomplete case: %+v", c)
			}
			var log [][]byte
			for _, statement := range v.Logs[c.Log] {
				log = append(log, decode(t, statement))
			}
			verified, err := pagemodel.VerifyLog(v.SpaceID, owner, member, log)
			check(t, err)
			a, err := verified.Fold(v.PageID)
			check(t, err)
			if number(a.Policy.Epoch) != v.Epoch {
				t.Fatal("epoch", a.Policy.Epoch)
			}
			p := &spacestore.PageSnapshot{Authority: a, Secret: secret, Devices: map[string]*pagemodel.CertificateChain{}}
			for _, name := range c.Chains {
				chain, err := pagemodel.ParseCertificateChain(decode(t, v.Chains[name].Chain))
				check(t, err)
				p.Devices[v.Chains[name].DeviceID] = chain
			}
			for i, e := range c.Envelopes {
				obj, err := pagemodel.ParseObjectJSON(decode(t, e.Envelope))
				check(t, err)
				h, err := obj.Header()
				check(t, err)
				hash := [32]byte(decode(t, e.Hash))
				if got, err := obj.Hash(); err != nil || got != hash {
					t.Fatalf("envelope hash %x, %v", got, err)
				}
				seq, err := strconv.ParseUint(e.Seq, 10, 64)
				check(t, err)
				entry := spacestore.Envelope{Stream: spacestore.Stream{Page: v.PageID, ID: e.Stream, Epoch: a.Policy.Epoch}, Namespace: spacestore.Namespace(e.Namespace),
					Sequence: seq, Hash: hash, Previous: [32]byte(decode(t, e.Previous)), Bytes: obj.Bytes()}
				_, signer, err := openEntry(p, entry, false)
				if c.Expect == "admit" || i < len(c.Envelopes)-1 {
					if err != nil || signer != e.Stream {
						t.Fatalf("envelope %d: signer %q, %v", i+1, signer, err)
					}
					continue
				}
				if err == nil {
					t.Fatal("admitted an envelope that the file refuses")
				}
				want, ok := linkRefusals[c.Name]
				if !ok {
					t.Fatal("no refusal is known for this case")
				}
				chain := p.Devices[e.Stream]
				cert, err := chain.Certificate()
				check(t, err)
				// The envelope opens with the case's fields and the key its chain
				// names, so only its author's authority is refused.
				context := pagemodel.ObjectContext{Space: v.SpaceID, Page: v.PageID, Epoch: v.Epoch, Kind: "update", Namespace: e.Namespace, AuthorDevice: e.Stream,
					MembershipRevision: h.Context.MembershipRevision, StreamSeq: e.Seq, PrevHash: entry.Previous}
				if _, err := obj.OpenObject(context, secret, cert.SigningKey); err != nil {
					t.Fatal("the envelope does not open:", err)
				}
				revision, err := strconv.ParseUint(h.Context.MembershipRevision, 10, 64)
				check(t, err)
				step := "Writer"
				if _, err := a.Writer(chain, e.Stream, e.Namespace, revision, nil); err == nil {
					step = "AdmitsPrefix"
					if a.AdmitsPrefix(cert, h, hash, revision) {
						step = "OpenObject"
					}
				}
				if step != want.step {
					t.Errorf("refused by %s, want %s", step, want.step)
				}
				link, known := a.Principal(cert.IssuerKind, cert.IssuerID)
				if !want.why(linkEntry{a, chain, cert, e.Namespace, revision, link, known}) {
					t.Error("refused for another reason than the case's")
				}
			}
		})
	}
}
