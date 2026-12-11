package ops

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// `tmt ops squad digest` (digest_command.rs).

const digestMaxMS = 86_400_000

func digestDurationInvalid() *SquadError {
	return newError("SQUAD_DIGEST_DURATION_INVALID", "Use whole s/m/h segments from 1s through 24h (for example 30m or 1h30m), or off.")
}

// digestDuration reads whole s/m/h segments, 1s through 24h.
func digestDuration(text string) (uint64, *SquadError) {
	var total, number uint64
	digits := false
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c >= '0' && c <= '9' {
			digits = true
			if number > (^uint64(0)-uint64(c-'0'))/10 {
				return 0, digestDurationInvalid()
			}
			number = number*10 + uint64(c-'0')
			continue
		}
		unit := map[byte]uint64{'s': 1000, 'm': 60_000, 'h': 3_600_000}[c]
		if unit == 0 || !digits || number > ^uint64(0)/unit || total > ^uint64(0)-number*unit {
			return 0, digestDurationInvalid()
		}
		total += number * unit
		number, digits = 0, false
	}
	if digits || total < 1000 || total > digestMaxMS {
		return 0, digestDurationInvalid()
	}
	return total, nil
}

// digestAdmission turns an identity refusal into the digest permission one.
func digestAdmission(err *SquadError) *SquadError {
	switch err.Code {
	case "CALLER_IDENTITY_AMBIGUOUS", "SQUAD_SENDER_UNKNOWN", "NAME_NOT_FOUND", "SQUAD_DIGEST_PERMISSION_DENIED":
		return hintedError("SQUAD_DIGEST_PERMISSION_DENIED", err.Message, " ", "Ask the recorded user or this squad's current lead to manage digest.")
	}
	return err
}

func runDigestCommand(core *Core, sub *Matches) (Outcome, *SquadError) {
	if sub.Sub != nil {
		switch sub.Sub.Command.Spec.Name {
		case "suggest":
			return digestSuggest(core, sub.Sub)
		case "suggestions":
			document, err := ReadDigestOwner(core)
			if err != nil {
				return Outcome{}, err
			}
			return done(document.Encode()), nil
		}
	}
	input, given := sub.Value("duration")
	var window uint64
	if given && input != "off" {
		var err *SquadError
		if window, err = digestDuration(input); err != nil {
			return Outcome{}, err
		}
	}
	squad, err := ResolveSquad(core, cronFlag(sub, "squad"))
	if err != nil {
		return Outcome{}, err
	}
	actor, err := managementActor(core, nil, digestRules)
	if err != nil {
		return Outcome{}, digestAdmission(err)
	}
	roster, err := managementAdmit(core, squad, actor, digestRules)
	if err != nil {
		return Outcome{}, digestAdmission(err)
	}
	selector, _ := sub.Value("member")
	target, err := managementMember(core, selector, digestRules)
	if err != nil {
		return Outcome{}, err
	}
	member := false
	for _, listed := range roster {
		member = member || listed.ID == target.ID
	}
	if !member {
		return Outcome{}, newError("SQUAD_NOT_A_MEMBER", "The digest target must be an active member of this squad.")
	}
	policies, err := readDigestPolicies(core, []string{target.ID})
	if err != nil {
		return Outcome{}, err
	}
	policy := policies[target.ID]
	if !given {
		return done(policy.row().Set("identityId", policy.identityID).Set("revision", Num(policy.revision)).Set("member", target.Name)), nil
	}
	owner, err := CurrentUser(core)
	if err != nil {
		return Outcome{}, err
	}
	if owner == nil {
		return Outcome{}, hintedError("SQUAD_DIGEST_OWNER_REQUIRED", "Core has no user name for the owner.", " ", "Set your name with tmt ops squad me <name>.")
	}
	fields := Obj("identityId", target.ID, "ownerIdentityId", owner.ID, "setterIdentityId", actor.ID, "expectedRevision", Num(policy.revision))
	operation := "digest.policy.clear"
	if input != "off" {
		until := nowMS() + window
		if until > maxSafeMS {
			return Outcome{}, digestDurationInvalid()
		}
		fields.Set("untilMs", Num(until))
		operation = "digest.policy.set"
	}
	document, err := core.API(operation, fields)
	if err != nil {
		if err.Code == "DIGEST_REVISION_CONFLICT" {
			return Outcome{}, hintedError(err.Code, err.Message, " ", "Reload and retry.")
		}
		return Outcome{}, err
	}
	object, ok := document.(*Object)
	if !ok {
		object = Obj()
	}
	return done(object.Set("member", target.Name)), nil
}

func digestSuggest(core *Core, flags *Matches) (Outcome, *SquadError) {
	var sets [][2]string
	for _, pair := range flags.Values("set") {
		key, value, ok := strings.Cut(pair, "=")
		if !ok {
			return Outcome{}, newError("SQUAD_INPUT_INVALID", "Use --set FIELD=VALUE.")
		}
		sets = append(sets, [2]string{strings.TrimSpace(key), value})
	}
	plan, _ := flags.Value("plan")
	card, err := SuggestDigest(core, DigestSuggestRequest{Identity: cronFlag(flags, "identity"), Plan: plan, Sets: sets, Note: cronFlag(flags, "note")})
	if err != nil {
		return Outcome{}, err
	}
	affects := make([]any, len(card.Affects))
	for i, member := range card.Affects {
		affects[i] = member[1]
	}
	return done(Obj("suggested", true, "id", card.ID, "plan", card.PlanName, "affects", affects)), nil
}

func digestText(document any, term clistyle.Terminal) string {
	var b strings.Builder
	object, _ := document.(*Object)
	switch {
	case Path(document, "suggested") == true:
		plan, ok := Str(Path(document, "plan"))
		if !ok {
			plan = "the plan"
		}
		clistyle.WriteSuccess(&b, term, "Suggested a change to "+plan+"; it waits for Apply in Ops Activity.")
	case object != nil && object.Has("suggestions"):
		owner, ok := Str(Path(document, "owner", "name"))
		if !ok {
			owner = "none"
		}
		cards, _ := Arr(Path(document, "suggestions"))
		open := 0
		for _, card := range cards {
			if Path(card, "state") == "open" {
				open++
			}
		}
		clistyle.WriteSuccess(&b, term, "Digest owner: "+owner+" · "+formatUint(uint64(open))+" open suggestions")
	default:
		member, ok := Str(Path(document, "member"))
		if !ok {
			member = "–"
		}
		line := member + ": digest off"
		if Path(document, "active") == true {
			label, ok := digestLabel(Obj("digest", document), nowMS())
			if !ok {
				label = "digest off"
			}
			line = member + ": " + label
		}
		clistyle.WriteSuccess(&b, term, line)
	}
	return b.String()
}

func (a *app) runDigest(sub *Matches) int {
	outcome, err := func() (Outcome, *SquadError) {
		core, err := discoverCore()
		if err != nil {
			return Outcome{}, err
		}
		config, err := LoadConfig(core)
		if err != nil {
			return Outcome{}, err
		}
		if err := MigrateMe(core, config); err != nil {
			return Outcome{}, err
		}
		return runDigestCommand(core, sub)
	}()
	return a.finishOutcome(outcome, err, func(term clistyle.Terminal) string {
		return digestText(outcome.Document, term)
	}, nil)
}
