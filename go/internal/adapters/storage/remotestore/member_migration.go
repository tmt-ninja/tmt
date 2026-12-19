package remotestore

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
)

var errMemberTime = errors.New("Member or machine changed, is unavailable, or belongs to another remote. Review and confirm again.")

// Each existing grant becomes its own member, including revoked grants. The
// designation, if still proved by the key and machine, changes only that member.
func migrateMembers(ctx context.Context, tx *sql.Tx) error {
	grants, err := legacyMemberGrants(ctx, tx)
	if err != nil {
		return err
	}
	if len(grants) != 0 {
		machine, err := machineIn(ctx, tx)
		if err != nil {
			return err
		}
		for _, grant := range grants {
			if err := insertMemberMapping(ctx, tx, machine.ID, grant); err != nil {
				return err
			}
		}
	}
	return syncMemberDesignation(ctx, tx)
}

type memberGrant struct {
	id, name, scopes string
	issued           int64
	disabled         bool
}

func legacyMemberGrants(ctx context.Context, tx *sql.Tx) ([]memberGrant, error) {
	rows, err := tx.QueryContext(ctx, "SELECT client_id, name, scopes, issued_at_ms, disabled FROM grants ORDER BY client_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var grants []memberGrant
	for rows.Next() {
		var grant memberGrant
		if err := rows.Scan(&grant.id, &grant.name, &grant.scopes, &grant.issued, &grant.disabled); err != nil {
			return nil, err
		}
		grants = append(grants, grant)
	}
	return grants, rows.Err()
}

func insertMemberMapping(ctx context.Context, tx *sql.Tx, machineID string, grant memberGrant) error {
	if grant.issued < 0 || grant.issued > 9_007_199_254_740_991 {
		return errMemberTime
	}
	var revoked any
	if grant.disabled {
		revoked = grant.issued
	}
	_, sending := slices.BinarySearch(strings.Split(grant.scopes, " "), "talk")
	if _, err := tx.ExecContext(ctx, "INSERT INTO members VALUES (?1,?2,'user',?3,?4,1,?5,?6)",
		machineID, grant.id, grant.name, sending, grant.issued, revoked); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO member_machines VALUES (?1,?2,?2,?3)", machineID, grant.id, grant.issued)
	return err
}

func syncMemberDesignation(ctx context.Context, tx *sql.Tx) error {
	// A role reflects the owner designation; the role itself grants no authority.
	if _, err := tx.ExecContext(ctx, `UPDATE members SET role='user',revision=revision+1
		WHERE role='owner' AND NOT EXISTS(SELECT 1 FROM network_members n WHERE n.member_id=members.member_id) AND NOT EXISTS(
			SELECT 1 FROM member_machines mm
			JOIN settings_designation d ON d.client_id=mm.client_id
			JOIN machine m ON m.singleton=d.singleton
			JOIN grants g ON g.client_id=d.client_id
			WHERE mm.remote_id=members.remote_id AND mm.member_id=members.member_id
			AND d.machine_id=m.machine_id AND d.public_key=g.public_key)`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE members SET role='owner',revision=revision+1
		WHERE role!='owner' AND revoked_at_ms IS NULL AND EXISTS(
			SELECT 1 FROM member_machines mm
			JOIN settings_designation d ON d.client_id=mm.client_id
			JOIN machine m ON m.singleton=d.singleton
			JOIN grants g ON g.client_id=d.client_id
			WHERE mm.remote_id=members.remote_id AND mm.member_id=members.member_id
			AND d.machine_id=m.machine_id AND d.public_key=g.public_key AND g.disabled=0)`)
	return err
}
