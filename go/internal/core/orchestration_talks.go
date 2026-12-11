package core

import (
	"cmp"
	"slices"
)

type OrchTalkFactsMode string

const (
	OrchTalkFactsTalks     OrchTalkFactsMode = "talks"
	OrchTalkFactsRoutesNow OrchTalkFactsMode = "routesNow"
	OrchTalkFactsRoutesAt  OrchTalkFactsMode = "routesAt"
)

func (mode OrchTalkFactsMode) Valid() bool {
	switch mode {
	case OrchTalkFactsTalks, OrchTalkFactsRoutesNow, OrchTalkFactsRoutesAt:
		return true
	default:
		return false
	}
}

type OrchTalkFactsQuery struct {
	MemberQuery  *string
	ObservedAtMs uint64
	Mode         OrchTalkFactsMode
}

type OrchTalkFactsPage struct {
	Policy      OrchPolicySnapshot
	SelectedIDs []IdentityID
	Pairs       []OrchTalkPair
}

type OrchTalkPair struct {
	FirstID, SecondID IdentityID
	Count             uint64
	LastAtMs          *uint64
	WindowStartMs     uint64
	HeldCount         uint64
	Held              []OrchHeldTalk
	HasLiveHold       bool
}

// OrchTalkResumeFence contains all retained holds, including expired ones,
// in native preview order.
type OrchTalkResumeFence struct {
	ConfigurationRevision uint64
	Held                  []OrchHeldTalk
}

type OrchHeldTalk struct {
	RequestID             RequestID
	FromID, ToID          IdentityID
	HeldAtMs, ExpiresAtMs uint64
}

type OrchSendingRoute string

const (
	OrchSendingAllowed    OrchSendingRoute = "allowed"
	OrchSendingGranted    OrchSendingRoute = "granted"
	OrchSendingRestricted OrchSendingRoute = "restricted"
)

func (route OrchSendingRoute) Valid() bool {
	return route == OrchSendingAllowed || route == OrchSendingGranted || route == OrchSendingRestricted
}

type OrchSendingEvidence struct {
	AtMs, GrantUntilMs            uint64
	Count                         *uint64
	SenderIsLead, RecipientIsLead bool
}

type OrchSendingDecision struct {
	Route       OrchSendingRoute
	PairLimit   *uint32
	LimitSource OrchSource
	NeedsPerson bool
}

func OrchPairLimit(first, second *uint32) *uint32 {
	if first != nil && (second == nil || *first < *second) {
		return first
	}
	return second
}

// ResolveOrchSending evaluates the route and pair limit independently.
// A live grant admits the route while the writer may still hold the request.
func ResolveOrchSending(sender, recipient OrchEffective, evidence OrchSendingEvidence) OrchSendingDecision {
	decision := OrchSendingDecision{Route: OrchSendingAllowed}
	sending := sender.Sending.Value
	if sending != "anyone" && !(sending == "leads" && evidence.RecipientIsLead) {
		decision.Route = OrchSendingRestricted
		if evidence.AtMs < evidence.GrantUntilMs {
			decision.Route = OrchSendingGranted
		}
	}
	decision.PairLimit = OrchPairLimit(sender.TalkLimit.Value, recipient.TalkLimit.Value)
	if decision.PairLimit == nil {
		return decision
	}
	decision.LimitSource = sender.TalkLimit.Source
	if limit := recipient.TalkLimit.Value; limit != nil && *limit == *decision.PairLimit {
		decision.LimitSource = recipient.TalkLimit.Source
	}
	decision.NeedsPerson = decision.Route != OrchSendingRestricted && !evidence.SenderIsLead &&
		evidence.Count != nil && *evidence.Count >= uint64(*decision.PairLimit)
	return decision
}

const OrchMaxGrantMs = RetentionDayMs

// ChangeOrchRouteGrant mirrors the AllowRoute branch of native
// orchestration/mutation.rs::changed_snapshot at the preview instant.
func ChangeOrchRouteGrant(before OrchSnapshot, grant OrchRouteGrant, at uint64) (OrchSnapshot, error) {
	if actor := grant.GrantedBy; actor != nil {
		if _, active := before.Identities[*actor]; !active || !slices.Contains(before.Leads, *actor) {
			return OrchSnapshot{}, &RequestFailure{Code: "ORCH_NOT_PERMITTED",
				Message: "Only a person or a lead may do this; the calling agent is not a lead.", Status: 1}
		}
	}
	if grant.FromID == grant.ToID || at == 0 || grant.UntilMs <= at ||
		grant.UntilMs-at > OrchMaxGrantMs || !ValidJSSafeInteger(grant.UntilMs) {
		return OrchSnapshot{}, ErrOrchInput
	}
	if _, active := before.Identities[grant.FromID]; !active {
		return OrchSnapshot{}, ErrOrchMember
	}
	if _, active := before.Identities[grant.ToID]; !active {
		return OrchSnapshot{}, ErrOrchMember
	}
	after := before
	after.RouteGrants = make([]OrchRouteGrant, 0, len(before.RouteGrants)+1)
	for _, current := range before.RouteGrants {
		if current.UntilMs > at && (current.FromID != grant.FromID || current.ToID != grant.ToID) {
			after.RouteGrants = append(after.RouteGrants, current)
		}
	}
	after.RouteGrants = append(after.RouteGrants, grant)
	slices.SortFunc(after.RouteGrants, func(a, b OrchRouteGrant) int {
		if a.FromID != b.FromID {
			return cmp.Compare(a.FromID, b.FromID)
		}
		return cmp.Compare(a.ToID, b.ToID)
	})
	if slices.EqualFunc(before.RouteGrants, after.RouteGrants, sameOrchGrant) {
		return before, nil
	}
	if before.Revision >= MaxJSSafeInteger {
		return OrchSnapshot{}, ErrOrchLimit
	}
	after.Revision++
	return after, nil
}

func sameOrchGrant(a, b OrchRouteGrant) bool {
	if a.FromID != b.FromID || a.ToID != b.ToID || a.UntilMs != b.UntilMs {
		return false
	}
	if a.GrantedBy == nil || b.GrantedBy == nil {
		return a.GrantedBy == nil && b.GrantedBy == nil
	}
	return *a.GrantedBy == *b.GrantedBy
}
