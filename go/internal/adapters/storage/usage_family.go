package storage

import (
	"database/sql"
	"encoding/hex"
	stdjson "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

var errUsageFamily = errors.New("invalid consumption family evidence")

func readUsageFamilySnapshot(r records, id core.IdentityID) (*core.UsageFamilySnapshot, error) {
	stored, familyErr := readUsageFamily(r, id)
	rows, err := r.query("SELECT session FROM consumption_sources WHERE driver=? AND identity_id<>?", core.DriverCodex, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	snapshot := &core.UsageFamilySnapshot{Stored: stored, Corrupt: familyErr != nil}
	for rows.Next() {
		var session string
		if err := rows.Scan(&session); err != nil {
			return nil, err
		}
		snapshot.OtherSessions = append(snapshot.OtherSessions, session)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	slices.Sort(snapshot.OtherSessions)
	snapshot.OtherSessions = slices.Compact(snapshot.OtherSessions)
	return snapshot, nil
}

func readUsageFamily(r records, id core.IdentityID) (*core.UsageFamily, error) {
	var family core.UsageFamily
	var edge, closed []byte
	var warm int
	h := &family.Header
	err := r.one("SELECT session,scan,edge,closed,warm FROM consumption_family WHERE identity_id=?", id).
		Scan(&h.Session, &h.Scan, &edge, &closed, &warm)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	h.Warm = warm == 1
	if warm < 0 || warm > 1 || jsontext.Value(edge).Kind() != '[' ||
		decodeUsageJSON(edge, &h.Edge) != nil || !decodeFamilyCounts(closed, &h.Closed) || !validUsageFamilyHeader(*h) {
		return nil, errUsageFamily
	}

	rows, err := r.query("SELECT file,child,parent,base,state,touched_ms FROM consumption_family_files WHERE identity_id=? ORDER BY file", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var m core.UsageFamilyMember
		var base, state []byte
		if err := rows.Scan(&m.File, &m.Child, &m.Parent, &base, &state, &m.TouchedMs); err != nil {
			return nil, err
		}
		if !decodeFamilyCounts(base, &m.Base) || !decodeFamilyCounter(state, &m.State) || !validUsageFamilyMember(m) {
			return nil, errUsageFamily
		}
		family.Members = append(family.Members, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &family, nil
}

func applyUsageFamily(r records, id core.IdentityID, write core.UsageFamilyWrite) error {
	if write.Reset {
		if _, err := r.exec("DELETE FROM consumption_family WHERE identity_id=?", id); err != nil {
			return fmt.Errorf("reset consumption family: %w", err)
		}
	}
	if h := write.Header; h != nil {
		if !validUsageFamilyHeader(*h) {
			return errUsageFamily
		}
		edge, err := json.Marshal(h.Edge)
		if err != nil {
			return errUsageFamily
		}
		closed, err := json.Marshal(h.Closed)
		if err != nil {
			return errUsageFamily
		}
		if _, err := r.exec(`INSERT INTO consumption_family(identity_id,session,scan,edge,closed,warm) VALUES(?,?,?,?,?,?)
			ON CONFLICT(identity_id) DO UPDATE SET session=excluded.session,scan=excluded.scan,edge=excluded.edge,closed=excluded.closed,warm=excluded.warm`,
			id, h.Session, h.Scan, string(edge), string(closed), h.Warm); err != nil {
			return fmt.Errorf("write consumption family header: %w", err)
		}
	}
	for _, file := range write.Deletes {
		if _, err := r.exec("DELETE FROM consumption_family_files WHERE identity_id=? AND file=?", id, file); err != nil {
			return fmt.Errorf("delete consumption family member: %w", err)
		}
	}
	for _, m := range write.Upserts {
		if !validUsageFamilyMember(m) {
			return errUsageFamily
		}
		base, err := json.Marshal(m.Base)
		if err != nil {
			return errUsageFamily
		}
		state, err := encodeFamilyCounter(m.State)
		if err != nil {
			return errUsageFamily
		}
		if _, err := r.exec(`INSERT INTO consumption_family_files(identity_id,file,child,parent,base,state,touched_ms) VALUES(?,?,?,?,?,?,?)
			ON CONFLICT(identity_id,file) DO UPDATE SET child=excluded.child,parent=excluded.parent,base=excluded.base,state=excluded.state,touched_ms=excluded.touched_ms`,
			id, m.File, m.Child, m.Parent, string(base), string(state), m.TouchedMs); err != nil {
			return fmt.Errorf("write consumption family member: %w", err)
		}
	}
	return nil
}

func validUsageFamilyHeader(h core.UsageFamilyHeader) bool {
	if len(h.Session) == 0 || len(h.Session) > 256 || !utf8.ValidString(h.Session) || len(h.Edge) > 64 || !h.Closed.Valid() {
		return false
	}
	if h.Scan != nil {
		scan := *h.Scan
		if len(scan) != 19 || !utf8.ValidString(scan) {
			return false
		}
		for _, dateField := range []string{scan[:4], scan[5:7], scan[8:10]} {
			if _, err := strconv.ParseUint(strings.TrimPrefix(dateField, "+"), 10, 32); err != nil {
				return false
			}
		}
	}
	for _, file := range h.Edge {
		if familyRolloutSession(file) == "" {
			return false
		}
	}
	return true
}

var usageFamilyRollout = regexp.MustCompile(`^([0-9]{4})/([0-9]{2})/([0-9]{2})/rollout-([0-9]{4})-([0-9]{2})-([0-9]{2})T[0-9]{2}-[0-9]{2}-[0-9]{2}-(.+)\.jsonl$`)

func familyRolloutSession(file string) string {
	parts := usageFamilyRollout.FindStringSubmatch(file)
	if parts == nil || parts[1] != parts[4] || parts[2] != parts[5] || parts[3] != parts[6] || !validFamilyUUID(parts[7]) {
		return ""
	}
	return parts[7]
}

func validFamilyUUID(value string) bool {
	switch len(value) {
	case 32:
		_, err := hex.DecodeString(value)
		return err == nil
	case 38:
		if value[0] != '{' || value[37] != '}' {
			return false
		}
		value = value[1:37]
	case 45:
		if !strings.HasPrefix(value, "urn:uuid:") {
			return false
		}
		value = value[9:]
	}
	return core.ValidUUID(strings.ToLower(value))
}

func validUsageFamilyMember(m core.UsageFamilyMember) bool {
	return m.Child != "" && familyRolloutSession(m.File) == m.Child && validFamilyUUID(m.Parent) &&
		m.TouchedMs > 0 && m.TouchedMs <= math.MaxInt64 && m.Base.Valid() &&
		withinUsageTokens(m.Base.Tokens(), m.State.Value.UsageTokens) && m.State.Family == nil &&
		(m.State.Cursor == nil || m.State.Cursor.Valid()) &&
		validConsumptionReading(&core.ConsumptionLatest{Consumption: m.State.Value})
}

func familyFields(data []byte, required ...string) (map[string]jsontext.Value, bool) {
	var fields map[string]jsontext.Value
	if json.Unmarshal(data, &fields) != nil || fields == nil {
		return nil, false
	}
	for _, key := range required {
		if kind := fields[key].Kind(); kind == 0 || kind == 'n' {
			return nil, false
		}
	}
	return fields, true
}

func decodeFamilyCounts(data []byte, counts *core.UsageCounts) bool {
	_, ok := familyFields(data, "input", "output", "cached")
	return ok && decodeUsageJSON(data, counts) == nil
}

func decodeFamilyCounter(data []byte, state *core.UsageCounterState) bool {
	var wire struct {
		Value  jsontext.Value `json:"value"`
		Cursor jsontext.Value `json:"cursor"`
		Family jsontext.Value `json:"family"`
	}
	if decodeUsageJSON(data, &wire) != nil || wire.Family.Kind() != 0 && wire.Family.Kind() != 'n' {
		return false
	}
	fields, ok := familyFields(wire.Value, "inputTokens", "outputTokens", "cachedInputTokens",
		"epoch", "sequence", "observedAtMs", "complete", "gap")
	if !ok {
		return false
	}
	modelDocument := fields["deltaByModel"]
	if modelDocument.Kind() == 'n' {
		modelDocument = nil
	}
	models, ok := usage.ReadCounterModels(modelDocument)
	if !ok {
		return false
	}
	delete(fields, "deltaByModel")
	value, err := json.Marshal(fields)
	if err != nil || decodeUsageJSON(value, &state.Value) != nil {
		return false
	}
	state.Value.DeltaByModel = models
	if kind := wire.Cursor.Kind(); kind == 0 || kind == 'n' {
		return true
	}
	cursor, ok := familyFields(wire.Cursor, "dev", "ino", "offset")
	if !ok || decodeUsageJSON(wire.Cursor, &state.Cursor) != nil {
		return false
	}
	if state.Cursor.Counts != nil && !decodeFamilyCounts(cursor["counts"], state.Cursor.Counts) {
		return false
	}
	return true
}

var familyCounterMarshalers = json.JoinMarshalers(usageMarshalers, json.MarshalFunc(func(rows []core.UsageModel) ([]byte, error) {
	return json.Marshal(usage.CounterModelTuples(rows))
}))

// Native State::document stores compact model tuples and the legacy window
// shape, while the member retains its original cursor and counter.
func encodeFamilyCounter(state core.UsageCounterState) ([]byte, error) {
	if limits := state.Value.RateLimits; limits != nil {
		legacy := *limits
		legacy.Windows = slices.Clone(limits.Windows)
		for i := range legacy.Windows {
			legacy.Windows[i].ObservedAtMs = nil
		}
		state.Value.RateLimits = &legacy
	}
	return json.Marshal(state, json.WithMarshalers(familyCounterMarshalers), stdjson.OmitEmptyWithLegacySemantics(true))
}
