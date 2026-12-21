package settings

import (
	"maps"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type AutoCaps struct {
	WaitMs uint64
	Count  uint64
}

type MemberMode struct {
	Identity string
	Mode     string
}

// TickSettings is one validated read of the extension configuration.
type TickSettings struct {
	Config
	switchOff  bool
	lowMaxWait uint64
	setter     string
	caps       AutoCaps
	members    map[string]map[string]any
}

func LoadForTick(path string) (TickSettings, *Failure) {
	data, failure := read(path)
	if failure != nil {
		return TickSettings{}, failure
	}
	document, failure := decode(data)
	if failure != nil {
		return TickSettings{}, failure
	}
	config, failure := validate(document)
	if failure != nil {
		return TickSettings{}, failure
	}
	settings := TickSettings{Config: config, switchOff: document["enabled"] == false,
		caps: storedCaps(document), members: map[string]map[string]any{}}
	settings.lowMaxWait = storedLowMaxWait(document)
	settings.setter, _ = document["defaultSetByIdentityId"].(string)
	members, _ := document["members"].(map[string]any)
	for id, row := range members {
		settings.members[id] = row.(map[string]any)
	}
	return settings, nil
}

func (s TickSettings) ConfiguredMembers() ([]MemberMode, *Failure) {
	if len(s.members) > 256 {
		return nil, invalid("Digest receiving supports at most 256 configured member overrides")
	}
	modes := make([]MemberMode, 0, len(s.members))
	for _, id := range slices.Sorted(maps.Keys(s.members)) {
		modes = append(modes, MemberMode{Identity: id, Mode: ModeText(s.members[id]["mode"].(string))})
	}
	return modes, nil
}

// Effective is the old Core fallback when receiving sync is absent.
func (s TickSettings) Effective(id string) string {
	if s.switchOff {
		return "off"
	}
	if row, found := s.members[id]; found {
		return ModeText(row["mode"].(string))
	}
	return s.Default
}

func (s TickSettings) RecordedSetter(id string) string {
	if row, found := s.members[id]; found {
		setter, _ := row["setByIdentityId"].(string)
		return setter
	}
	return s.setter
}

func (s TickSettings) AutoCaps(id string) AutoCaps {
	own := storedCaps(s.members[id])
	if own.WaitMs == 0 {
		own.WaitMs = s.caps.WaitMs
	}
	if own.WaitMs == 0 {
		own.WaitMs = 300_000
	}
	if own.Count == 0 {
		own.Count = s.caps.Count
	}
	if own.Count == 0 {
		own.Count = 5
	}
	return own
}

func storedCaps(row map[string]any) AutoCaps {
	wait, _ := row["maxWait"].(string)
	ms, _ := DurationMillis(wait)
	count, _ := row["maxCount"].(int64)
	return AutoCaps{WaitMs: ms, Count: uint64(count)}
}

// MemberSetting returns only the member's own stored override and attribution.
func (s TickSettings) MemberSetting(id string) (mode string, setter *string, at *uint64) {
	row := s.members[id]
	if row == nil {
		return "", nil, nil
	}
	mode = ModeText(row["mode"].(string))
	if value, ok := row["setByIdentityId"].(string); ok {
		setter = &value
	}
	if value, ok := row["setAtMs"].(int64); ok {
		ms := uint64(value)
		at = &ms
	}
	return mode, setter, at
}

// OwnAutoCaps omits caps inherited from the global setting.
func (s TickSettings) OwnAutoCaps(id string) AutoCaps { return storedCaps(s.members[id]) }

// Keep the existing digest.toml key as the fallback for each new message.
func storedLowMaxWait(row map[string]any) uint64 {
	text, _ := row["lowInterval"].(string)
	ms, _ := DurationMillis(text)
	return ms
}

func (s TickSettings) LowMaxWaitMs(id string) uint64 {
	if n := storedLowMaxWait(s.members[id]); n != 0 {
		return n
	}
	if s.lowMaxWait != 0 {
		return s.lowMaxWait
	}
	return core.DefaultLowMaxWaitMs
}
