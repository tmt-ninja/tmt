package door

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
)

type settingChoice struct {
	Value jsontext.Value `json:"value"`
	Label string         `json:"label"`
}

type settingUnit struct {
	Singular string  `json:"singular"`
	Plural   string  `json:"plural"`
	Per      float64 `json:"per"`
}

// catalogSetting names each member of Core's settings catalog that the browser
// gets (contracts/remote-channel-v1.md, Owner browser reads). A member that is
// not named here stays on the machine: its paths, and a folder's own value.
type catalogSetting struct {
	Key          string          `json:"key"`
	Title        string          `json:"title"`
	Summary      string          `json:"summary"`
	Applies      string          `json:"applies"`
	Caution      string          `json:"caution,omitempty"`
	Kind         string          `json:"kind"`
	Choices      []settingChoice `json:"choices,omitempty"`
	Unit         *settingUnit    `json:"unit,omitempty"`
	Minimum      *float64        `json:"minimum,omitempty"`
	Maximum      *float64        `json:"maximum,omitempty"`
	Default      jsontext.Value  `json:"default"`
	DefaultLabel string          `json:"defaultLabel"`
	Value        jsontext.Value  `json:"value"`
	ValueLabel   string          `json:"valueLabel"`
	Changed      bool            `json:"changed"`
	Inactive     string          `json:"inactive,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	Command      string          `json:"command,omitempty"`
	FilePath     string          `json:"filePath,omitempty"`
}

type browserSetting struct {
	catalogSetting
	// Invalid stands for Core's `problem`, whose text names a local path.
	Invalid bool `json:"invalid,omitzero"`
}

type settingGroup[S any] struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Advanced bool   `json:"advanced"`
	Settings []S    `json:"settings"`
}

func browserSettings(raw jsontext.Value) ([]settingGroup[browserSetting], bool) {
	var groups []settingGroup[struct {
		catalogSetting
		Problem string `json:"problem"`
	}]
	if json.Unmarshal(raw, &groups) != nil || len(groups) == 0 {
		return nil, false
	}
	shown := make([]settingGroup[browserSetting], len(groups))
	for i, group := range groups {
		shown[i] = settingGroup[browserSetting]{ID: group.ID, Title: group.Title, Advanced: group.Advanced, Settings: []browserSetting{}}
		for _, setting := range group.Settings {
			if setting.Key == "" || len(setting.Default) == 0 || len(setting.Value) == 0 {
				return nil, false
			}
			shown[i].Settings = append(shown[i].Settings, browserSetting{setting.catalogSetting, setting.Problem != ""})
		}
	}
	return shown, true
}
