package cli

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// orchDuration is a whole number of milliseconds up to limit, or 0. It needs a
// unit, because nobody can see whether a bare number means seconds or minutes.
func orchDuration(text string, limit uint64) uint64 {
	number, unit := "", uint64(0)
	for _, suffix := range []struct {
		label string
		ms    uint64
	}{{"ms", 1}, {"s", 1000}, {"m", 60_000}, {"h", 3_600_000}, {"d", core.RetentionDayMs}} {
		if raw, ok := strings.CutSuffix(text, suffix.label); ok {
			number, unit = raw, suffix.ms
			break
		}
	}
	whole, fraction, point := strings.Cut(number, ".")
	if unit == 0 || !decimalText(whole) || point && (!decimalText(fraction) || len(fraction) > 9) {
		return 0
	}
	count, err := strconv.ParseUint(whole, 10, 64)
	if err != nil || count > limit/unit {
		return 0
	}
	ms := count * unit
	if point {
		digits, _ := strconv.ParseUint(fraction, 10, 64)
		scale := uint64(1)
		for range fraction {
			scale *= 10
		}
		if digits*unit%scale != 0 {
			return 0
		}
		ms += digits * unit / scale
	}
	if ms > limit {
		return 0
	}
	return ms
}

// durationProblem says why text is not the time that a command needs.
func durationProblem(text, use string) string {
	if text != "" && strings.Trim(text, "0123456789.") == "" {
		return fmt.Sprintf("%q needs a unit, for example 5m or 1h.", text)
	}
	return fmt.Sprintf("%q is not a time that this takes. %s", text, use)
}

// orchTime is an instant as a person reads it, in the zone of the plans.
func orchTime(view orchestration.OverviewView, ms uint64) string {
	zone, err := time.LoadLocation(view.TimeZone)
	if err != nil {
		zone = time.Local
	}
	return time.UnixMilli(int64(ms)).In(zone).Format("2006-01-02 15:04")
}

// changedMembers names who a plan change reaches and what changes for them.
func changedMembers(after orchestration.OverviewView, changes []orchestration.PreviewChange) string {
	if len(changes) == 0 {
		return "Nothing changes for anybody right now."
	}
	names := make(map[core.IdentityID]string, len(after.Members))
	for _, member := range after.Members {
		names[member.IdentityID] = string(member.Name)
	}
	parts := make([]string, len(changes))
	for i, change := range changes {
		name, ok := names[change.IdentityID]
		if !ok {
			name = string(change.IdentityID)
		}
		parts[i] = name + " (" + strings.Join(change.Fields, ", ") + ")"
	}
	return "It changes now: " + strings.Join(parts, ", ") + "."
}

func writeOrchLine(w io.Writer, text string) error {
	_, err := io.WriteString(w, clistyle.Escape(text)+"\n")
	return err
}

// jobFields are the parts of a job's definition as a person reads them, by name.
func jobFields(candidate *orchestration.JobCandidate, names map[core.IdentityID]core.Name) (map[string]string, error) {
	fields := map[string]string{}
	if candidate == nil {
		return fields, nil
	}
	data, err := json.Marshal(candidate)
	if err != nil {
		return nil, err
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	for key, value := range document {
		switch value := value.(type) {
		case nil:
		case string:
			fields[key] = value
		case map[string]any:
			parts := make([]string, 0, len(value))
			for _, name := range slices.Sorted(maps.Keys(value)) {
				if value[name] == nil || name == "anchorMs" {
					continue
				}
				text, ok := value[name].(string)
				if !ok {
					raw, err := json.Marshal(value[name], json.Deterministic(true))
					if err != nil {
						return nil, err
					}
					text = string(raw)
				}
				parts = append(parts, name+" "+text)
			}
			fields[key] = strings.Join(parts, ", ")
		default:
			raw, err := json.Marshal(value, json.Deterministic(true))
			if err != nil {
				return nil, err
			}
			fields[key] = string(raw)
		}
	}
	delete(fields, "ownerIdentityId")
	if fields["priority"] == "" {
		fields["priority"] = "normal"
	}
	fields["owner"] = jobOwnerName(candidate.OwnerID, names)
	return fields, nil
}

func jobOwnerName(id *core.IdentityID, names map[core.IdentityID]core.Name) string {
	if id == nil {
		return "nobody"
	}
	if name, ok := names[*id]; ok {
		return string(name)
	}
	return string(*id)
}

// jobOwnerNames reads the names of the owners that a preview mentions.
func jobOwnerNames(ctx context.Context, store ports.Store, preview orchestration.JobWritePreview) (map[core.IdentityID]core.Name, error) {
	names := map[core.IdentityID]core.Name{}
	var ids []*core.IdentityID
	if preview.Before != nil {
		ids = append(ids, preview.Before.Definition.OwnerID)
	}
	if preview.After != nil {
		ids = append(ids, preview.After.OwnerID)
	}
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		for _, id := range ids {
			if id == nil {
				continue
			}
			owner, err := core.ResolveIdentity(tx.Identities(), string(*id))
			if err != nil {
				return err
			}
			if owner != nil {
				names[*id] = owner.Name
			}
		}
		return nil
	})
	return names, err
}
