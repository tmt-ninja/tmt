package ops

import "sort"

// Digest policies on rows (digest.rs enrich): one bounded optional read.

const digestLimit = 256

type digestPolicy struct {
	identityID                                string
	active                                    bool
	revision, untilMS, remainingMS, heldCount uint64
}

func readDigestPolicies(core *Core, ids []string) (map[string]*Object, *SquadError) {
	list := make([]any, len(ids))
	for i, id := range ids {
		list[i] = id
	}
	document, err := core.API("digest.policy.show", Obj("identities", list))
	if err != nil {
		return nil, err
	}
	invalid := unavailable("Core returned an incomplete digest policy.")
	policies, ok := Arr(Path(document, "policies"))
	if !ok {
		return nil, invalid
	}
	var read []digestPolicy
	for _, value := range policies {
		number := func(key string) (uint64, bool) {
			n, ok := U64(Path(value, key))
			return n, ok && n <= maxSafeMS
		}
		var p digestPolicy
		var okID, okActive bool
		p.identityID, okID = Str(Path(value, "identityId"))
		p.active, okActive = Path(value, "active").(bool)
		if !okID {
			return nil, invalid
		}
		var ok1, ok2, ok3, ok4 bool
		p.revision, ok1 = number("revision")
		if !ok1 || !okActive {
			return nil, invalid
		}
		p.untilMS, ok2 = number("digestUntilMs")
		p.remainingMS, ok3 = number("remainingMs")
		p.heldCount, ok4 = number("heldCount")
		if !ok2 || !ok3 || !ok4 {
			return nil, invalid
		}
		read = append(read, p)
	}
	if len(read) != len(ids) {
		return nil, unavailable("Core returned a mismatched digest policy.")
	}
	rows := map[string]*Object{}
	for i, p := range read {
		if p.identityID != ids[i] {
			return nil, unavailable("Core returned a mismatched digest policy.")
		}
		rows[p.identityID] = Obj("active", p.active, "digestUntilMs", Num(int64(p.untilMS)), "remainingMs", Num(int64(p.remainingMS)), "heldCount", Num(int64(p.heldCount)))
	}
	return rows, nil
}

func collectDigestIDs(value any, active map[string]bool, ids map[string]bool) {
	switch typed := value.(type) {
	case *Object:
		if _, named := typed.Get("name").(string); named && typed.Has("fields") {
			if id, ok := typed.Get("id").(string); ok && active[id] {
				ids[id] = true
			}
		}
		for _, key := range typed.Keys() {
			collectDigestIDs(typed.Get(key), active, ids)
		}
	case []any:
		for _, item := range typed {
			collectDigestIDs(item, active, ids)
		}
	}
}

func setDigest(value any, rows map[string]*Object) {
	switch typed := value.(type) {
	case *Object:
		if id, ok := typed.Get("id").(string); ok && typed.Has("fields") {
			if row, found := rows[id]; found {
				typed.Set("digest", row.Clone())
			} else {
				typed.Remove("digest")
			}
		}
		for _, key := range typed.Keys() {
			setDigest(typed.Get(key), rows)
		}
	case []any:
		for _, item := range typed {
			setDigest(item, rows)
		}
	}
}

// EnrichDigest gives active members' rows their digest policy; a failed
// read leaves the documents as they are.
func EnrichDigest(core *Core, documents []*Object, active map[string]bool) {
	found := map[string]bool{}
	for _, document := range documents {
		collectDigestIDs(document, active, found)
	}
	ids := make([]string, 0, len(found))
	for id := range found {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	if len(ids) > digestLimit {
		ids = ids[:digestLimit]
	}
	if len(ids) == 0 {
		return
	}
	rows, err := readDigestPolicies(core, ids)
	if err != nil {
		return
	}
	for _, document := range documents {
		setDigest(document, rows)
	}
}
