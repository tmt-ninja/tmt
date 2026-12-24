// Package squadrole is the one definition of a squad's lead, read by Core's job
// rules and by Ops, which may not import Core.
package squadrole

// LeadMarker is the squad metadata field that records the lead.
const LeadMarker = "lead.marker"

// RoomPrefix starts the name of a room that is a squad.
const RoomPrefix = "squad-"

// IsLead reports the lead marker, or the older role = lead field when no marker
// is set.
func IsLead(marker *bool, role string) bool {
	if marker != nil {
		return *marker
	}
	return role == "lead"
}
