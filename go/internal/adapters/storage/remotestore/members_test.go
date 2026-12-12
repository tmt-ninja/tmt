package remotestore

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type family struct {
	*Store
	t       *testing.T
	a, b    remoteprotocol.Grant
	request Association
	root    string
}

func household(t *testing.T) *family {
	t.Helper()
	f := &family{root: t.TempDir(), t: t}
	f.reopen()
	f.a, _ = fixtureBrowserGrant()
	f.b = f.a
	f.b.ClientID = remoteprotocol.NewID()
	f.b.PublicKey[0]++
	for _, g := range []remoteprotocol.Grant{f.a, f.b} {
		if _, err := f.CommitGrant(t.Context(), g, remoteprotocol.NewID(), [32]byte{}); err != nil {
			t.Fatal(err)
		}
	}
	m, err := f.Machine(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.request = Association{remoteprotocol.NewID(), m.ID, f.a.ClientID, 1, f.b.ClientID, 1}
	return f
}

func (f *family) reopen() {
	if f.Store != nil {
		if err := f.Close(); err != nil {
			f.t.Fatal(err)
		}
	}
	s, err := OpenServing(f.t.Context(), f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	f.Store = s
	f.t.Cleanup(func() { s.Close() })
}

func (f *family) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *family) check(query string, want int) {
	f.t.Helper()
	var got int
	if err := f.db.QueryRow(query).Scan(&got); err != nil || got != want {
		f.t.Fatalf("%s: got %d, want %d (%v)", query, got, want, err)
	}
}

func (f *family) join() AssociationOutcome {
	f.t.Helper()
	out, err := f.Associate(f.t.Context(), nil, f.request)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestAssociationRefusalsAreAtomic(t *testing.T) {
	for _, kind := range []string{"foreign", "stale member", "stale grant", "expired", "revoked", "user", "bad ID", "receipt failure", "target revoked", "capacity"} {
		t.Run(kind, func(t *testing.T) {
			f := household(t)
			var actor *remoteprotocol.Grant
			switch kind {
			case "foreign":
				f.request.RemoteID = remoteprotocol.NewID()
			case "stale member":
				f.request.MemberRevision++
			case "stale grant":
				f.request.GrantRevision++
			case "expired":
				f.exec("UPDATE grants SET expires_at_ms=1 WHERE client_id=?", f.b.ClientID)
			case "revoked":
				f.exec("UPDATE grants SET disabled=1 WHERE client_id=?", f.b.ClientID)
			case "target revoked":
				f.exec("UPDATE members SET revoked_at_ms=1 WHERE member_id=?", f.a.ClientID)
			case "user":
				actor = &f.a
			case "bad ID":
				f.request.ClientID = "bad"
			case "receipt failure":
				f.exec("CREATE TRIGGER fail BEFORE INSERT ON management_receipts BEGIN SELECT RAISE(ABORT,'blocked'); END")
			case "capacity":
				f.exec("WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1000) INSERT INTO management_receipts SELECT i,?,'op',zeroblob(32),1,0,1,'{}' FROM n", f.b.ClientID)
			}
			if _, err := f.Associate(t.Context(), actor, f.request); err == nil {
				t.Fatal("accepted")
			}
			f.check("SELECT count(*) FROM member_machines WHERE client_id=member_id", 2)
			f.check("SELECT count(*) FROM grants WHERE revision=1", 2)
			f.check("SELECT count(*) FROM members WHERE revision=1", 2)
			f.check("SELECT count(*) FROM management_receipts WHERE operation='remote.members.associate'", 0)
		})
	}
}

func TestCompetingAssociationAndExpiredOriginalCannotMoveDevice(t *testing.T) {
	f := household(t)
	original := f.join()
	f.reopen()
	if again := f.join(); again.Member.Revision != original.Member.Revision || again.GrantRevision != 2 {
		t.Fatal(again)
	}
	f.exec("UPDATE management_receipts SET deadline_ms=1")
	for _, kind := range []string{"expired original", "different intent", "competing writer"} {
		t.Run(kind, func(t *testing.T) {
			req := f.request
			if kind == "different intent" {
				req.MemberRevision++
			}
			if kind == "competing writer" {
				req.OperationID = remoteprotocol.NewID()
				req.MemberRevision = 2
			}
			if _, err := f.Associate(t.Context(), nil, req); err == nil {
				t.Fatal("accepted")
			}
			f.check("SELECT count(*) FROM members WHERE revoked_at_ms IS NOT NULL", 1)
			f.check("SELECT count(*) FROM management_receipts", 1)
		})
	}
}

func TestTerminalRefusesStaleTargetsAndAmbiguousNames(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	if _, err := f.ResolveMember(ctx, f.a.Name); err == nil || !strings.Contains(err.Error(), "REMOTE_MEMBER_AMBIGUOUS") {
		t.Fatal(err)
	}
	if _, err := f.ResolveMachine(ctx, f.a.Name); err == nil {
		t.Fatal("name selected machine")
	}
	target, err := f.ResolveMachine(ctx, f.a.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"grant", "member", "remote", "association"} {
		t.Run(field, func(t *testing.T) {
			stale := target
			switch field {
			case "grant":
				stale.GrantRevision++
			case "member":
				stale.MemberRevision++
			case "remote":
				stale.RemoteID = remoteprotocol.NewID()
			case "association":
				stale.MemberID = f.b.ClientID
			}
			if _, err := f.TerminalMachine(ctx, stale, "remove", "", ""); err == nil {
				t.Fatal("removed stale machine")
			}
		})
	}
	if _, err := f.TerminalMachine(ctx, target, "designate", "", "wrong"); err == nil {
		t.Fatal("wrong origin")
	}
	if _, err := f.TerminalMachine(ctx, target, "undesignate", "", ""); err == nil {
		t.Fatal("missing designation")
	}
	if _, err := f.Designate(ctx, f.b.ClientID, f.b.Origin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.TerminalMachine(ctx, target, "undesignate", "", ""); err == nil {
		t.Fatal("removed another designation")
	}
	target.MemberRevision++
	if _, err := f.TerminalMember(ctx, target.MemberTarget, "revoke", "", false); err == nil {
		t.Fatal("stale member")
	}
	f.check("SELECT count(*) FROM grants WHERE disabled=0", 2)
	f.check("SELECT count(*) FROM management_receipts", 0)
}

func TestTerminalAdmissionExpiresAndLateWriterRollsBack(t *testing.T) {
	f := household(t)
	m := f.join().Member
	target := m.Target()
	tx, err := f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
	defer cancel()
	_, err = f.TerminalMember(ctx, target, "sending", "", true)
	tx.Rollback()
	if err == nil || ctx.Err() == nil {
		t.Fatal("writer outlived admission")
	}
	f.exec("CREATE TRIGGER late BEFORE UPDATE ON members BEGIN SELECT RAISE(ABORT,'late'); END")
	if _, err := f.TerminalMember(t.Context(), target, "sending", "", true); err == nil {
		t.Fatal("partial commit")
	}
	f.check("SELECT count(*) FROM grants WHERE scopes='status.read'", 2)
	f.check("SELECT count(*) FROM members WHERE sending_enabled=1", 0)
}

func TestNoRevivedGrantOrDesignation(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	for _, field := range []string{"identity", "revision", "disabled", "duplicate"} {
		t.Run(field, func(t *testing.T) {
			g := f.a
			switch field {
			case "identity":
				g.ClientID = "bad"
			case "revision":
				g.Revision++
			case "disabled":
				g.Disabled = true
			}
			if _, err := f.ConfirmMemberGrant(ctx, g); err == nil {
				t.Fatal("confirmed invalid grant")
			}
			f.check("SELECT count(*) FROM members", 2)
		})
	}
	if _, err := f.Designate(ctx, f.a.ClientID, f.a.Origin); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Revoke(ctx, f.a.ClientID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetTalk(ctx, f.a.ClientID, true); err == nil {
		t.Fatal("revived talk")
	}
	if _, err := f.Designate(ctx, f.a.ClientID, f.a.Origin); err == nil {
		t.Fatal("designated revoked")
	}
	f.check("SELECT count(*) FROM settings_designation", 0)
}

func TestDisclosureRevalidatesBrowserAndDesignation(t *testing.T) {
	for _, change := range []string{"key", "revision", "revoke", "designation", "origin", "expired", "owner label"} {
		t.Run(change, func(t *testing.T) {
			f := household(t)
			ctx := t.Context()
			if _, err := f.Designate(ctx, f.a.ClientID, f.a.Origin); err != nil {
				t.Fatal(err)
			}
			roster, err := f.ManagementRead(ctx, &f.a, ManagementInput{Operation: "remote.members.list", Limit: 1})
			if err != nil {
				t.Fatal(err)
			}
			summary, err := f.ManagementRead(ctx, &f.a, ManagementInput{Operation: "remote.members.summary"})
			if err != nil {
				t.Fatal(err)
			}
			switch change {
			case "key":
				f.a.PublicKey[0]++
			case "revision":
				f.a.Revision++
			case "origin":
				f.a.Origin = "http://localhost"
			case "expired":
				f.exec("UPDATE grants SET expires_at_ms=1")
			case "revoke":
				if _, err := f.Revoke(ctx, f.a.ClientID); err != nil {
					t.Fatal(err)
				}
			case "designation":
				if _, err := f.Designate(ctx, f.b.ClientID, f.b.Origin); err != nil {
					t.Fatal(err)
				}
			case "owner label":
				f.exec("DELETE FROM settings_designation")
			}
			for _, v := range []ManagementView{roster, summary} {
				if err := f.ValidateView(ctx, &f.a, v); err == nil {
					t.Fatal("disclosed obsolete authority")
				}
			}
		})
	}
}

func TestAdoptedEffectCannotOutliveDesignationOrDeadline(t *testing.T) {
	for _, change := range []string{"deadline", "designation", "membership"} {
		t.Run(change, func(t *testing.T) {
			f := household(t)
			ctx := t.Context()
			if _, err := f.Designate(ctx, f.a.ClientID, f.a.Origin); err != nil {
				t.Fatal(err)
			}
			in := ManagementInput{Operation: "remote.devices.rename", ID: remoteprotocol.NewID(), ClientID: f.b.ClientID, Name: "unsafe"}
			if prev, err := f.adoptManagement(ctx, f.a, in); err != nil || prev != nil {
				t.Fatal(prev, err)
			}
			switch change {
			case "deadline":
				f.exec("UPDATE management_receipts SET deadline_ms=1")
			case "designation":
				f.exec("DELETE FROM settings_designation")
			case "membership":
				f.exec("UPDATE member_machines SET member_id=?", f.b.ClientID)
			}
			if _, err := f.effectManagement(ctx, f.a, in); err == nil {
				t.Fatal("authority loss allowed effect")
			}
			f.check("SELECT count(*) FROM grants WHERE name='unsafe'", 0)
			f.check("SELECT count(*) FROM management_receipts WHERE outcome LIKE '%unknown%'", 1)
		})
	}
}
