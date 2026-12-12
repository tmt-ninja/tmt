package remotestore

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func TestFrozenMembersAndOperationBackfill(t *testing.T) {
	for _, version := range []int{8, 13, 14} {
		t.Run(map[int]string{8: "unknown last use", 13: "frozen members", 14: "existing associations only"}[version], func(t *testing.T) {
			db := openLedgerFixture(t, 0)
			if version == 8 {
				for i := range version {
					if err := applyMigration(t.Context(), db, i); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				execLedgerFixture(t, db, "DROP TABLE _migrations")
				load := func(name string) {
					data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "extensions", "tmt-remote", "rust", "tmt-remote", "tests", "fixtures", "members", name))
					if err != nil {
						t.Fatal(err)
					}
					execLedgerFixture(t, db, string(data))
				}
				load("schema13.sql")
				if version == 14 {
					load("schema14-members.sql")
				}
			}
			execLedgerFixture(t, db, "INSERT INTO machine VALUES(1,?,'/r/aaaaaaaaaaaaaaaa')", legacyMachineID)
			g, _ := fixtureBrowserGrant()
			for _, id := range []string{g.ClientID, "opaque"} {
				execLedgerFixture(t, db, "INSERT INTO grants VALUES(?,?,'browser','https://same.example','Same','all','agents.read talk','hold',1,999,7,0)", id, g.PublicKey[:])
				execLedgerFixture(t, db, "INSERT INTO operations(id,client_id,operation,digest,frozen,phase,receipt,updated_ms,grant_revision) VALUES(?1,?1,'dispatch.create',zeroblob(32),x'1234','uncertain','{}',1,7)", id)
				g.PublicKey[0]++
			}
			g, _ = fixtureBrowserGrant()
			if version == 14 {
				execLedgerFixture(t, db, "INSERT INTO members VALUES(?,?,'user','Machine',0,1,1,NULL)", legacyMachineID, g.ClientID)
				execLedgerFixture(t, db, "INSERT INTO member_machines VALUES(?1,?2,?2,1)", legacyMachineID, g.ClientID)
			} else {
				execLedgerFixture(t, db, "INSERT INTO settings_designation VALUES(1,?,?,?)", legacyMachineID, g.ClientID, g.PublicKey[:])
				execLedgerFixture(t, db, "INSERT INTO management_receipts VALUES('old',?,'remote.devices.rename',zeroblob(32),7,1,999,'{ }')", g.ClientID)
			}
			for range 2 {
				if err := migrate(t.Context(), db); err != nil {
					t.Fatal(err)
				}
			}
			f := family{Store: &Store{db: db}, t: t}
			f.check("SELECT count(*) FROM grants WHERE revision=7 AND mode='hold' AND scopes='agents.read talk'", 2)
			f.check("SELECT count(*) FROM operations WHERE frozen=x'1234' AND phase='uncertain'", 2)
			f.check("SELECT count(*) FROM device_last_use", 0)
			if version == 14 {
				f.check("SELECT count(*) FROM operations WHERE member_id=client_id", 1)
				f.check("SELECT count(*) FROM operations WHERE client_id='opaque' AND member_id IS NULL", 1)
			} else {
				f.check("SELECT count(*) FROM members WHERE role='owner' AND sending_enabled=1 AND revision=2", 1)
				f.check("SELECT count(*) FROM management_receipts WHERE outcome='{ }'", 1)
				f.check("SELECT count(*) FROM operations WHERE member_id=client_id", 2)
			}
		})
	}
}

func TestReconfirmationChangesIncarnationAndPreservesOriginals(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	in := ManagementInput{ID: remoteprotocol.NewID(), Operation: "remote.members.rename", MemberTarget: MemberTarget{f.request.RemoteID, f.a.ClientID, 1}, Name: "New"}
	if _, err := f.adoptManagement(ctx, f.a, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.effectManagement(ctx, f.a, in); err != nil {
		t.Fatal(err)
	}
	f.reopen()
	if got, err := f.adoptManagement(ctx, f.a, in); err != nil || got["state"] != "committed" {
		t.Fatal(got, err)
	}
	f.exec("INSERT INTO management_receipts VALUES('legacy',?,'old',zeroblob(32),1,1,9007199254740991,'{  }')", f.a.ClientID)
	if _, err := f.Revoke(ctx, f.a.ClientID); err != nil {
		t.Fatal(err)
	}
	g := f.a
	g.Mode = "hold"
	g.Scopes = append(g.Scopes, "talk")
	tx, err := f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := confirmMemberGrant(ctx, tx, g); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO management_receipts SELECT * FROM management_receipts"); err == nil {
		t.Fatal("duplicate receipt")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	f.check("SELECT count(*) FROM grants WHERE disabled=1", 1)
	tx, err = f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	m, err := confirmMemberGrant(ctx, tx, g)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO management_receipts VALUES('pair',?,'confirm',zeroblob(32),3,1,2,'{}')", g.ClientID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.reopen()
	current, ok, err := f.Grant(ctx, g.ClientID)
	if err != nil || !ok || current.Revision != 3 || current.Mode != "direct" || !slices.Equal(current.Scopes, f.a.Scopes) || m.MemberID == g.ClientID || m.SendingEnabled {
		t.Fatal(m, current, err)
	}
	for _, id := range []string{in.ID, "legacy"} {
		if _, err := f.ManagementRead(ctx, &current, ManagementInput{Operation: "remote.management.operation", ID: id}); remoteCode(err) != "REMOTE_MANAGEMENT_UNAVAILABLE" {
			t.Fatal(id, err)
		}
	}
	f.check("SELECT count(*) FROM management_receipts WHERE outcome='{  }'", 1)
	f.check("SELECT count(*) FROM management_receipts WHERE id='pair'", 1)
}

func TestRepairedDeviceCannotReadBoundDispatch(t *testing.T) {
	f := newJournalFixture(t)
	msg := f.message()
	ctx := t.Context()
	if _, err := f.adopt(msg, f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Revoke(ctx, f.grant.ClientID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.ConfirmMemberGrant(ctx, f.grant); err != nil {
		t.Fatal(err)
	}
	g, ok, err := f.store.Grant(ctx, f.grant.ClientID)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if _, err := f.store.OwnedRecord(ctx, g, msg.Envelope().ID, f.now); err == nil {
		t.Fatal("previous member dispatch disclosed")
	}
}

func TestPersonAndMachineSelectorsAcrossReopen(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	m, err := f.ResolveMember(ctx, f.a.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.TerminalMember(ctx, m.Target(), "rename", f.b.ClientID, false); err != nil {
		t.Fatal(err)
	}
	f.reopen()
	if got, err := f.ResolveMember(ctx, f.b.ClientID); err != nil || got.MemberID != f.b.ClientID {
		t.Fatal(got, err)
	}
	target, err := f.ResolveMachine(ctx, f.a.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.TerminalMachine(ctx, target, "rename", "Tablet", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ResolveMember(ctx, "Tablet"); err == nil {
		t.Fatal("machine selected person")
	}
	if _, err := f.TerminalMachine(ctx, target, "designate", "", f.a.Origin); err != nil {
		t.Fatal(err)
	}
	target, err = f.ResolveMachine(ctx, f.a.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.TerminalMachine(ctx, target, "undesignate", "", ""); err != nil {
		t.Fatal(err)
	}
	target, err = f.ResolveMachine(ctx, f.a.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.TerminalMachine(ctx, target, "remove", "", ""); err != nil {
		t.Fatal(err)
	}
	f.check("SELECT count(*) FROM grants WHERE disabled=0 AND name='Browser'", 1)
	f.check("SELECT count(*) FROM members WHERE display_name='Tablet'", 0)
	f.check("SELECT count(*) FROM management_receipts", 0)
}

func TestTerminalSendingFencesEveryChangedMachineAndPreservesNarrowerScope(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	m := f.join().Member
	for _, id := range []string{f.a.ClientID, f.b.ClientID} {
		g, ok, err := f.Grant(ctx, id)
		if !ok || err != nil {
			t.Fatal(err)
		}
		if err := f.StartSession(ctx, g, remoteprotocol.NewID(), remoteprotocol.NewID(), g.IssuedAtMs); err != nil {
			t.Fatal(err)
		}
	}
	c, err := f.TerminalMember(ctx, m.Target(), "sending", "", true)
	if err != nil || len(c.Clients) != 2 {
		t.Fatal(c, err)
	}
	f.check("SELECT count(*) FROM sessions WHERE ended_reason='REMOTE_GRANT_CHANGED'", 2)
	f.check("SELECT count(*) FROM grants WHERE scopes='status.read talk'", 2)
	f.exec("UPDATE grants SET scopes='status.read' WHERE client_id=?", f.b.ClientID)
	m, err = f.ResolveMember(ctx, m.MemberID)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := f.TerminalMember(ctx, m.Target(), "sending", "", true); err != nil || c.Changed {
		t.Fatal(c, err)
	}
	f.check("SELECT count(*) FROM grants WHERE scopes='status.read'", 1)
	if c, err := f.TerminalMember(ctx, m.Target(), "revoke", "", false); err != nil || len(c.Clients) != 2 {
		t.Fatal(c, err)
	}
	f.check("SELECT count(*) FROM grants WHERE disabled=1", 2)
	f.check("SELECT count(*) FROM management_receipts", 1)
}

func TestLastUseFollowsAssociationAndSurvivesRevoke(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	if _, err := f.Designate(ctx, f.a.ClientID, f.a.Origin); err != nil {
		t.Fatal(err)
	}
	f.request.MemberRevision = 2
	summary := func(count uint64, last *uint64) {
		t.Helper()
		v, err := f.ManagementRead(ctx, &f.a, ManagementInput{Operation: "remote.members.summary"})
		if err != nil {
			t.Fatal(err)
		}
		when := v.Result["lastActiveAtMs"].(*uint64)
		if *v.Result["memberCount"].(*uint64) != count || (when == nil) != (last == nil) || when != nil && *when != *last {
			t.Fatal(v.Result)
		}
	}
	summary(2, nil)
	sid, window := remoteprotocol.NewID(), remoteprotocol.NewID()
	now := f.b.IssuedAtMs
	if err := f.StartSession(ctx, f.b, sid, window, now); err != nil {
		t.Fatal(err)
	}
	if err := f.ConsumeSequence(ctx, f.b.ClientID, sid, window, 9, now+1); err == nil {
		t.Fatal("out of order")
	}
	summary(2, &now)
	// The earlier device usage remains a historical remote fact but not
	// a use of its new person. Keep the association boundary deterministic.
	f.exec("UPDATE device_last_use SET used_at_ms=1")
	m := f.join().Member
	list, err := f.ManagementRead(ctx, &f.a, ManagementInput{Operation: "remote.members.list", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, person := range list.Result["members"].([]map[string]any) {
		if person["lastUsedAtMs"].(*uint64) != nil {
			t.Fatal(person)
		}
	}
	in := ManagementInput{Operation: "remote.members.machines", Limit: 1, MemberTarget: m.Target()}
	first, err := f.ManagementRead(ctx, &f.a, in)
	if err != nil {
		t.Fatal(err)
	}
	token := first.Result["nextCursor"].(string)
	in.Cursor = &token
	second, err := f.ManagementRead(ctx, &f.a, in)
	if err != nil || len(second.Rows) != 1 || second.Rows[0]["clientId"] != f.b.ClientID || second.Result["nextCursor"] != nil {
		t.Fatal(second, err)
	}
	in.MemberID = f.b.ClientID
	if _, err := f.ManagementRead(ctx, &f.a, in); err == nil {
		t.Fatal("cursor crossed members")
	}
	if _, err := f.Revoke(ctx, f.b.ClientID); err != nil {
		t.Fatal(err)
	}
	if err := f.ValidateView(ctx, &f.a, second); err == nil {
		t.Fatal("obsolete machine page")
	}
	f.reopen()
	earlier := uint64(1)
	summary(1, &earlier)
	if got := f.join(); got.GrantRevision != 2 || got.Member.Revision != m.Revision {
		t.Fatal(got)
	}
}

func TestBrowserPolicyReportsEveryFencedGrantAndRollsBackOnAuditFailure(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	f.join()
	if _, err := f.Designate(ctx, f.a.ClientID, f.a.Origin); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{f.a.ClientID, f.b.ClientID} {
		g, ok, err := f.Grant(ctx, id)
		if !ok || err != nil {
			t.Fatal(err)
		}
		if err := f.StartSession(ctx, g, remoteprotocol.NewID(), remoteprotocol.NewID(), g.IssuedAtMs); err != nil {
			t.Fatal(err)
		}
	}
	in := ManagementInput{Operation: "remote.devices.talk", ID: remoteprotocol.NewID(), ClientID: f.b.ClientID, Enabled: true}
	_, run, err := f.BeginManagement(ctx, f.a, in)
	if err != nil {
		t.Fatal(err)
	}
	f.exec("CREATE TRIGGER fail_audit BEFORE INSERT ON audit WHEN NEW.decision='committed' BEGIN SELECT RAISE(ABORT,'late');END")
	if _, err := run(f.Store); err == nil {
		t.Fatal("effect committed")
	}
	f.check("SELECT count(*) FROM sessions WHERE ended_reason IS NULL", 2)
	f.check("SELECT count(*) FROM grants WHERE scopes='status.read'", 2)
	f.exec("DROP TRIGGER fail_audit")
	if _, err := run(f.Store); err == nil {
		t.Fatal("unknown effect reran")
	}
	if got, err := f.adoptManagement(ctx, f.a, in); err != nil || got["state"] != "unknown" {
		t.Fatal(got, err)
	}
	in.ID = remoteprotocol.NewID()
	_, run, err = f.BeginManagement(ctx, f.a, in)
	if err != nil {
		t.Fatal(err)
	}
	change, err := run(f.Store)
	if err != nil || len(change.Clients) != 2 || change.Result["sessionEnded"] != true {
		t.Fatal(change, err)
	}
	f.check("SELECT count(*) FROM sessions WHERE ended_reason IS NULL", 0)
	f.check("SELECT count(*) FROM grants WHERE scopes='status.read talk'", 2)
}

func TestManagementAndDispatchCannotReuseIDs(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	if _, err := f.Designate(ctx, f.a.ClientID, f.a.Origin); err != nil {
		t.Fatal(err)
	}
	id := remoteprotocol.NewID()
	f.exec("INSERT INTO operations(id,client_id,operation,digest,frozen,phase,receipt,updated_ms,grant_revision) VALUES(?,?,'dispatch.create',zeroblob(32),x'1234','uncertain','{}',1,1)", id, f.a.ClientID)
	in := ManagementInput{Operation: "remote.devices.revoke", ID: id, ClientID: f.b.ClientID}
	if _, err := f.adoptManagement(ctx, f.a, in); remoteCode(err) != "REMOTE_INTENT_CONFLICT" {
		t.Fatal(err)
	}
	f.check("SELECT count(*) FROM management_receipts", 0)
}

func TestFirstConfirmationAndAssociationPreserveNarrowerGrant(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	g := f.a
	g.PublicKey[1]++
	g.ClientID = "client"
	if _, err := f.CommitGrant(ctx, g, remoteprotocol.NewID(), [32]byte{}); err == nil {
		t.Fatal("noncanonical ID")
	}
	if _, err := f.ConfirmMemberGrant(ctx, g); remoteCode(err) != "REMOTE_STATE_UNAVAILABLE" {
		t.Fatal(err)
	}
	f.check("SELECT count(*) FROM grants", 2)
	f.check("SELECT count(*) FROM members", 2)
	g.ClientID = remoteprotocol.NewID()
	g.Scopes = []string{"status.read", "talk"}
	g.Agents = `["` + remoteprotocol.NewID() + `"]`
	g.Mode = "hold"
	m, err := f.ConfirmMemberGrant(ctx, g)
	if err != nil || m.SendingEnabled || m.Role != "user" {
		t.Fatal(m, err)
	}
	after, ok, err := f.Grant(ctx, g.ClientID)
	if err != nil || !ok || after.Mode != "direct" || after.Agents != g.Agents || !slices.Equal(after.Scopes, []string{"status.read"}) {
		t.Fatal(after, err)
	}
	f.exec("UPDATE grants SET scopes='status.read talk',mode='hold' WHERE client_id=?", f.b.ClientID)
	f.exec("UPDATE members SET sending_enabled=1 WHERE member_id=?", f.b.ClientID)
	f.join()
	moved, ok, err := f.Grant(ctx, f.b.ClientID)
	if err != nil || !ok || moved.Mode != "hold" || moved.PublicKey != f.b.PublicKey || moved.Agents != f.b.Agents || !slices.Equal(moved.Scopes, f.b.Scopes) {
		t.Fatal(moved, err)
	}
}

func TestLateMemberFailureNeverCommitsPartialGrant(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	m := f.join().Member
	if _, err := f.Designate(ctx, f.a.ClientID, f.a.Origin); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE members SET revision=? WHERE member_id=?", maxSafeInt, m.MemberID)
	in := ManagementInput{ID: remoteprotocol.NewID(), Operation: "remote.members.sending", MemberTarget: MemberTarget{m.RemoteID, m.MemberID, maxSafeInt}, Enabled: true}
	_, run, err := f.BeginManagement(ctx, f.a, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(f.Store); remoteCode(err) != "REMOTE_MEMBER_CONFLICT" {
		t.Fatal(err)
	}
	f.check("SELECT count(*) FROM grants WHERE scopes='status.read'", 2)
	f.check("SELECT count(*) FROM management_receipts WHERE outcome LIKE '%unknown%'", 1)
	f.check("SELECT count(*) FROM members WHERE sending_enabled=1", 0)
}

func TestDesignationAndTalkPersistAcrossReopenWithoutKeyInheritance(t *testing.T) {
	f := household(t)
	ctx := t.Context()
	if _, err := f.Designate(ctx, f.a.ClientID, f.a.Origin); err != nil {
		t.Fatal(err)
	}
	f.reopen()
	view, err := f.ManagementRead(ctx, &f.a, ManagementInput{Operation: "remote.members.list", Limit: 1})
	if err != nil || view.Result["administrator"] != true {
		t.Fatal(view, err)
	}
	if _, err := f.Revoke(ctx, f.a.ClientID); err != nil {
		t.Fatal(err)
	}
	g := f.a
	g.ClientID = remoteprotocol.NewID()
	if _, err := f.CommitGrant(ctx, g, remoteprotocol.NewID(), [32]byte{}); err != nil {
		t.Fatal(err)
	}
	f.reopen()
	view, err = f.ManagementRead(ctx, &g, ManagementInput{Operation: "remote.members.list", Limit: 1})
	if err != nil || view.Result["administrator"] != false {
		t.Fatal(view, err)
	}
	if _, err := f.SetTalk(ctx, g.ClientID, true); err != nil {
		t.Fatal(err)
	}
	f.reopen()
	repeated, err := f.SetTalk(ctx, g.ClientID, true)
	if err != nil || repeated.Revision != 2 || !slices.Equal(repeated.Scopes, []string{"status.read", "talk"}) {
		t.Fatal(repeated, err)
	}
}
