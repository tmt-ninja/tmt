package storage

import (
	"context"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/squadrole"
)

// CheckJobWrite refuses what ApplyJobWrite would refuse its actor, so a preview
// answers before anyone is asked for consent.
func (s *Storage) CheckJobWrite(ctx context.Context, input core.OrchJobWrite) error {
	return s.transact(ctx, true, func(r records) error {
		return admitJobWrite(r, input.Actor, input.Expected, input.Definition)
	})
}

// admitJobWrite applies core.JobStanding to the job as it is and to the job the
// write would leave, so nobody can move a job beyond their own reach.
func admitJobWrite(r records, actor *core.JobActor, current core.OrchJobWriteFence, definition *core.OrchJobDefinition) error {
	if before := current.Job; before != nil {
		if definition != nil && !sameOptionalIdentity(before.OwnerID, definition.OwnerID) && sameOptionalString(before.RoomID, (*string)(definition.RoomID)) {
			// Asked as one question, so that a refusal never names the new owner.
			standing, err := jobStanding(r, before.OwnerID, definition.RoomID)
			if err != nil {
				return err
			}
			if failure := standing.AdmitNewOwner(actor); failure != nil {
				return failure
			}
		} else if err := admitJobState(r, actor, before.OwnerID, (*core.RoomID)(before.RoomID)); err != nil {
			return err
		}
	}
	if definition == nil {
		return nil
	}
	if err := admitJobState(r, actor, definition.OwnerID, definition.RoomID); err != nil {
		return err
	}
	if current.Job != nil && definition.OwnerID != nil && (current.Job.OwnerID == nil || *current.Job.OwnerID != *definition.OwnerID) {
		return admitJobOwner(r, *definition.OwnerID, definition.RoomID)
	}
	return nil
}

// admitJobOwner keeps a squad's job inside the squad when it gets a new owner.
func admitJobOwner(r records, owner core.IdentityID, room *core.RoomID) error {
	squad, err := jobSquad(r, room)
	if err != nil || squad == nil || slices.Contains(squad.Members, owner) {
		return err
	}
	var name string
	if err := r.one("SELECT name FROM identities WHERE id=?", owner).Scan(&name); err != nil {
		return err
	}
	return requestFailure("ORCH_JOB_OWNER_OUTSIDE", "Not changed: this is a job of squad "+squad.Name+", and "+name+
		" is not in it. Add it first: "+clistyle.ShellLine([]string{"tmt", "ops", "squad", "add", name, "--squad", squad.Name}), 1)
}

func admitJobState(r records, actor *core.JobActor, owner *core.IdentityID, room *core.RoomID) error {
	standing, err := jobStanding(r, owner, room)
	if err != nil {
		return err
	}
	if failure := standing.Admit(actor); failure != nil {
		return failure
	}
	return nil
}

func admitJobSend(r records, actor *core.JobActor, owner *core.IdentityID, room *core.RoomID) error {
	standing, err := jobStanding(r, owner, room)
	if err != nil {
		return err
	}
	if failure := standing.AdmitSend(actor); failure != nil {
		return failure
	}
	return nil
}

// CheckJobSend refuses a manual send RunJob would refuse, before consent.
func (s *Storage) CheckJobSend(ctx context.Context, id string, actor *core.JobActor) error {
	return s.transact(ctx, true, func(r records) error {
		job, _, err := readJobWriteEvidence(r, id)
		if err != nil || job == nil {
			return err
		}
		return admitJobSend(r, actor, job.OwnerID, (*core.RoomID)(job.RoomID))
	})
}

// HoldJob pauses a job, or clears its owner, only when this same transaction
// finds the owner gone: retired, or for a pause, off its squad. It needs no
// caller and changes nothing else.
func (s *Storage) HoldJob(ctx context.Context, input core.OrchJobHold) (core.OrchJobWriteResult, error) {
	var result core.OrchJobWriteResult
	if !validJobWriteID(&input.JobID) || !safeTime(input.Revision) || !validJobLabel(input.PausedBy, 128) || !jobWriteTime(input.AtMs) {
		return result, invalidJobWrite()
	}
	err := s.transact(ctx, false, func(r records) error {
		current, err := observeJobWrite(r, core.OrchJobWriteQuery{JobID: &input.JobID})
		if err != nil {
			return err
		}
		if current.Job == nil {
			return requestFailure("ORCH_JOB_NOT_FOUND", "No job has this ID. List them: tmt orch job ls", 3)
		}
		if current.Job.Revision != input.Revision {
			return jobWriteConflict()
		}
		gone, err := jobOwnerGone(r, current.Job, input.ClearOwner)
		if err != nil {
			return err
		}
		if !gone {
			return requestFailure("ORCH_JOB_OWNER_PRESENT", "The job's owner is still present; nothing was changed.", 1)
		}
		definition := jobWriteDefinition(current.Job, *current.FullMessage)
		if input.ClearOwner {
			definition.OwnerID = nil
		}
		if definition.Pause == nil {
			definition.Pause = &core.OrchJobPause{By: input.PausedBy, AtMs: input.AtMs}
		}
		schedule, err := encodeJobWriteSchedule(definition.Schedule)
		if err != nil {
			return err
		}
		result, err = storeJobWrite(r, current, &definition, input.JobID, schedule)
		return err
	})
	return result, err
}

func jobOwnerGone(r records, job *core.OrchJob, retiredOnly bool) (bool, error) {
	if job.OwnerID == nil {
		return false, nil
	}
	active, err := jobOwnerActive(r, job.OwnerID)
	if err != nil || !active {
		return err == nil, err
	}
	if retiredOnly {
		return false, nil
	}
	squad, err := jobSquad(r, (*core.RoomID)(job.RoomID))
	if err != nil || squad == nil {
		return false, err
	}
	return !slices.Contains(squad.Members, *job.OwnerID), nil
}

func jobStanding(r records, owner *core.IdentityID, room *core.RoomID) (core.JobStanding, error) {
	standing := core.JobStanding{Owner: owner}
	if owner != nil {
		identity, err := r.Identities().FindByID(*owner)
		if err != nil {
			return standing, err
		}
		standing.OwnerName = string(*owner)
		if identity != nil {
			standing.OwnerName = string(identity.Name)
		}
	}
	var err error
	standing.Squad, err = jobSquad(r, room)
	return standing, err
}

type jobMember struct {
	id           core.IdentityID
	name         string
	marker, role *string
}

// SquadLeads names, for each identity, the active squads it leads.
func (s *Storage) SquadLeads(ctx context.Context) (map[core.IdentityID][]string, error) {
	leads := map[core.IdentityID][]string{}
	err := s.transact(ctx, true, func(r records) error {
		rooms, err := scanRows(r, "SELECT room_id FROM office_meeting_rooms WHERE retired=0 AND name LIKE 'squad-%' ORDER BY name",
			func(row scanner) (core.RoomID, error) {
				var room core.RoomID
				err := row.Scan(&room)
				return room, err
			})
		if err != nil {
			return err
		}
		for _, room := range rooms {
			squad, err := jobSquad(r, &room)
			if err != nil {
				return err
			}
			if squad == nil {
				continue
			}
			for _, lead := range squad.Leads {
				leads[lead] = append(leads[lead], squad.Name)
			}
		}
		return nil
	})
	return leads, err
}

// jobSquad reads the squad of an active `squad-<name>` room and its leads.
func jobSquad(r records, room *core.RoomID) (*core.JobSquad, error) {
	if room == nil {
		return nil, nil
	}
	var roomName string
	err := r.one("SELECT name FROM office_meeting_rooms WHERE room_id=? AND retired=0", *room).Scan(&roomName)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	name, squad := strings.CutPrefix(roomName, "squad-")
	if !squad || name == "" {
		return nil, nil
	}
	members, err := scanRows(r, `SELECT i.id,i.name,
			(SELECT value FROM identity_metadata WHERE identity_id=i.id AND key=?2),
			(SELECT value FROM identity_metadata WHERE identity_id=i.id AND key=?3)
		FROM office_meeting_members m JOIN identities i ON i.id=m.identity_id
		WHERE m.room_id=?1 AND i.retired_at_ms IS NULL ORDER BY i.canonical_name`, func(row scanner) (jobMember, error) {
		var member jobMember
		err := row.Scan(&member.id, &member.name, &member.marker, &member.role)
		return member, err
	}, *room, "squad."+name+"."+squadrole.LeadMarker, "squad."+name+".role")
	if err != nil {
		return nil, err
	}
	result := &core.JobSquad{Name: name}
	for _, member := range members {
		result.Members = append(result.Members, member.id)
		var marker *bool
		if member.marker != nil {
			lead := *member.marker == "true"
			marker = &lead
		}
		role := ""
		if member.role != nil {
			role = *member.role
		}
		if squadrole.IsLead(marker, role) {
			result.Leads = append(result.Leads, member.id)
			result.LeadNames = append(result.LeadNames, member.name)
		}
	}
	return result, nil
}

// MemberLeads are the leads of every squad that has this member.
func (s *Storage) MemberLeads(ctx context.Context, member core.IdentityID) (map[core.IdentityID]string, error) {
	leads := map[core.IdentityID]string{}
	err := s.transact(ctx, true, func(r records) error {
		rooms, err := scanRows(r, `SELECT m.room_id FROM office_meeting_members m JOIN office_meeting_rooms o ON o.room_id=m.room_id
			WHERE m.identity_id=? AND o.retired=0 ORDER BY m.room_id`, func(row scanner) (core.RoomID, error) {
			var id core.RoomID
			err := row.Scan(&id)
			return id, err
		}, member)
		if err != nil {
			return err
		}
		for _, room := range rooms {
			squad, err := jobSquad(r, &room)
			if err != nil {
				return err
			}
			if squad == nil {
				continue
			}
			for i, id := range squad.Leads {
				leads[id] = squad.LeadNames[i]
			}
		}
		return nil
	})
	return leads, err
}
