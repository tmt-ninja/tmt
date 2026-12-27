package colabmodel

import (
	"encoding/base64"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// A page's fold reads only the statements that can concern it. It must agree
// with reading every statement in order, also at each earlier revision.
func TestAFoldAgreesWithReadingTheWholeLog(t *testing.T) {
	var a authorityVector
	readVector(t, "authority-v1.json", &a)
	var heads struct {
		Statements []struct{ Operation, Payload string }
	}
	readVector(t, "page-head-v1.json", &heads)
	seed, owner := [32]byte(vectorHex(t, a.Seed)), [32]byte(vectorHex(t, a.Public))
	payloads := map[string]string{}
	for _, s := range heads.Statements {
		payloads[s.Operation] = s.Payload
	}
	// The vector's member has the owner's key, which the log refuses.
	member := SigningPublicKey([32]byte{7})
	payloads["member.add"] = strings.Replace(payloads["member.add"], base64.RawURLEncoding.EncodeToString(owner[:]), base64.RawURLEncoding.EncodeToString(member[:]), 1)
	const one, two, three = "60000000-0000-4000-8000-000000000001", "70000000-0000-4000-8000-000000000001", "80000000-0000-4000-8000-000000000001"
	genesis, err := ParseStatementJSON(a.Statement)
	if err != nil {
		t.Fatal(err)
	}
	head, err := genesis.VerifyNext(a.Space, owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	log, statements := [][]byte{a.Statement}, []VerifiedStatement{head}
	for _, step := range []struct{ operation, page string }{
		{"member.add", ""}, {"page.share", one}, {"page.share", two}, {"member.role", ""},
		{"epoch.advance", one}, {"link.add", ""}, {"page.history", two}, {"retention.set", one},
		{"epoch.advance", two}, {"page.archive", one}, {"device.revoke", ""}, {"page.delete", two},
		{"page.unarchive", one}, {"member.remove", ""}, {"page.history", one}, {"link.remove", ""},
	} {
		payload := payloads[step.operation]
		payload = strings.Replace(payload, `"membershipRevision":"3"`, `"membershipRevision":"`+strconv.FormatUint(head.Head.Revision+1, 10)+`"`, 1)
		if step.page != "" {
			payload = strings.ReplaceAll(payload, one, step.page)
		}
		s, err := SignStatement(a.Space, &head.Head, step.operation, []byte(payload), seed)
		if err != nil {
			t.Fatal(step, err)
		}
		if head, err = s.VerifyNext(a.Space, owner, &head.Head); err != nil {
			t.Fatal(step, err)
		}
		raw, err := s.JSON()
		if err != nil {
			t.Fatal(err)
		}
		log, statements = append(log, raw), append(statements, head)
	}
	v, err := VerifyLog(a.Space, owner, head.Head.OwnerMember, log)
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range []string{one, two, three} {
		got, err := v.Fold(page)
		if err != nil {
			t.Fatal(page, err)
		}
		days := uint64(30)
		want := &Authority{Space: a.Space, Page: page, Policy: PagePolicy{Epoch: 1, RetentionDays: &days}, issuers: map[[2]string][]grant{}, revoked: map[string]VerifiedStatement{}}
		for _, s := range statements {
			if want.Policy.apply(page, s) != nil || want.enroll(s) != nil {
				t.Fatal(page, s.Head.Revision)
			}
			want.Head = s.Head
			if named := statementPage(s.Payload); named == "" || named == page {
				want.PageHead = s.Head
			}
			if p := got.policyAt(s.Head.Revision); !reflect.DeepEqual(p, want.Policy) {
				t.Errorf("%s at %d: %+v, want %+v", page, s.Head.Revision, p, want.Policy)
			}
		}
		got.policies = nil
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v\nwant %+v", page, got, want)
		}
	}
}
