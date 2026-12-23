package digestcmd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/squadrole"
)

// admit is the one rule for a member's digest, the same as in tmt ops squad
// digest and tmt orch focus: the member itself, a lead of a squad that has it,
// any agent with a lead's rights, because a PM works across squads, and the user. It returns the caller, empty for a terminal without an agent.
func (c coreClient) admit(ctx context.Context, target, name string) (string, *operationError) {
	caller, failure := c.caller(ctx)
	if failure != nil {
		if failure.Code == "IDENTITY_REQUIRED" {
			return "", nil
		}
		return "", failure
	}
	if caller == target {
		return caller, nil
	}
	user, failure := c.isUser(ctx, caller)
	if failure != nil || user {
		return caller, failure
	}
	leads, failure := c.leadsOf(ctx, target)
	if failure != nil {
		return "", failure
	}
	if _, ok := leads[caller]; ok {
		return caller, nil
	}
	admitted, failure := c.hasLeadRights(ctx, caller)
	if failure != nil || admitted {
		return caller, failure
	}
	who := name + " itself"
	names := make([]string, 0, len(leads))
	for _, lead := range leads {
		names = append(names, lead)
	}
	if slices.Sort(names); len(names) != 0 {
		who += ", its lead " + strings.Join(names, " or ")
	}
	return "", &operationError{"DIGEST_PERMISSION_DENIED", "Not changed: only " + who + ", another agent with a lead's rights or the user can change this digest, in their own terminal."}
}

func (c coreClient) isUser(ctx context.Context, id string) (bool, *operationError) {
	data, failure := c.api(ctx, "user.identity", struct{}{})
	if failure != nil {
		switch failure.Code {
		case "USER_NAME_UNAVAILABLE", "USER_NAME_INVALID", "USER_NAME_TAKEN":
			return false, nil
		}
		return false, failure
	}
	var user struct {
		ID string `json:"identityId"`
	}
	if json.Unmarshal(data, &user) != nil || !core.ValidUUID(user.ID) {
		return false, invalidCoreDocument()
	}
	return user.ID == id, nil
}

// hasLeadRights reads Core's list, the one that tmt orch leads shows.
func (c coreClient) hasLeadRights(ctx context.Context, id string) (bool, *operationError) {
	data, failure := c.api(ctx, "orchestration.read", struct {
		View  string `json:"view"`
		Limit int    `json:"limit"`
	}{"talks", 1})
	if failure != nil {
		return false, failure
	}
	var listed struct {
		Leads []struct {
			ID      string `json:"identityId"`
			Retired bool   `json:"retired"`
		} `json:"leads"`
	}
	if json.Unmarshal(data, &listed) != nil || listed.Leads == nil {
		return false, invalidCoreDocument()
	}
	for _, lead := range listed.Leads {
		if lead.ID == id && !lead.Retired {
			return true, nil
		}
	}
	return false, nil
}

// leadsOf names the leads of every squad that has this member.
func (c coreClient) leadsOf(ctx context.Context, member string) (map[string]string, *operationError) {
	data, failure := c.api(ctx, "board.rooms", struct{}{})
	if failure != nil {
		return nil, failure
	}
	var listed struct {
		Rooms []struct {
			ID      string   `json:"id"`
			Name    string   `json:"name"`
			Members []string `json:"memberIds"`
		} `json:"rooms"`
	}
	if json.Unmarshal(data, &listed) != nil || listed.Rooms == nil {
		return nil, invalidCoreDocument()
	}
	leads := map[string]string{}
	for _, room := range listed.Rooms {
		squad, ok := strings.CutPrefix(room.Name, squadrole.RoomPrefix)
		if !ok || !slices.Contains(room.Members, member) {
			continue
		}
		prefix := "squad." + squad + "."
		data, failure := c.api(ctx, "rooms.roster", struct {
			Room   string `json:"room"`
			Prefix string `json:"metadataPrefix"`
		}{room.ID, prefix})
		if failure != nil {
			return nil, failure
		}
		var roster struct {
			Members []struct {
				ID       string            `json:"id"`
				Name     string            `json:"name"`
				Metadata map[string]string `json:"metadata"`
			} `json:"members"`
		}
		if json.Unmarshal(data, &roster) != nil || roster.Members == nil {
			return nil, invalidCoreDocument()
		}
		for _, row := range roster.Members {
			var marker *bool
			if text, ok := row.Metadata[prefix+squadrole.LeadMarker]; ok {
				lead := text == "true"
				marker = &lead
			}
			if squadrole.IsLead(marker, row.Metadata[prefix+"role"]) {
				leads[row.ID] = row.Name
			}
		}
	}
	return leads, nil
}
