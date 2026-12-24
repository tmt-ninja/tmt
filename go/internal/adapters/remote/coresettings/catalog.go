// Package coresettings is what a browser gets to see of Core's settings, and
// the closed list of those that the owner browser may change.
package coresettings

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
)

// CatalogBytes bounds what Core may print for its settings.
const CatalogBytes = 256 << 10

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

// Setting is one row of Groups.
type Setting struct {
	catalogSetting
	// Invalid stands for Core's `problem`, whose text names a local path.
	Invalid bool `json:"invalid,omitzero"`
}

type section[S any] struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Advanced bool   `json:"advanced"`
	Settings []S    `json:"settings"`
}

// Groups is Core's settings catalog as a browser gets it.
type Groups []section[Setting]

// Project reads the groups of `tmt config ls --json`; false when they are not a
// catalog.
func Project(raw jsontext.Value) (Groups, bool) {
	var groups []section[struct {
		catalogSetting
		Problem string `json:"problem"`
	}]
	if json.Unmarshal(raw, &groups) != nil || len(groups) == 0 {
		return nil, false
	}
	shown := make(Groups, len(groups))
	for i, group := range groups {
		shown[i] = section[Setting]{ID: group.ID, Title: group.Title, Advanced: group.Advanced, Settings: []Setting{}}
		for _, setting := range group.Settings {
			if setting.Key == "" || len(setting.Default) == 0 || len(setting.Value) == 0 {
				return nil, false
			}
			shown[i].Settings = append(shown[i].Settings, Setting{setting.catalogSetting, setting.Problem != ""})
		}
	}
	return shown, true
}

// Setting finds one setting by its key.
func (g Groups) Setting(key string) (Setting, bool) {
	for _, group := range g {
		for _, setting := range group.Settings {
			if setting.Key == key {
				return setting, true
			}
		}
	}
	return Setting{}, false
}

// writable is the closed list of settings that the owner browser may change
// (contracts/remote-channel-v1.md, Core settings). It belongs to Remote and not
// to Core's catalog, so a new Core setting never becomes writable by itself.
var writable = []string{
	"notes.compactionReminder", "notifications.replyBatchWindowMs", "notifications.typingQuietMs",
	"preambleMode", "preambleEvery", "pasteEnterDelayMs", "ui.paneBadge", "exchange.retentionDays",
}

// Writable reports whether key is on the closed list.
func Writable(key string) bool { return slices.Contains(writable, key) }

// Access tells a browser what it may change now. It describes and authorizes
// nothing: every change is checked again.
type Access struct {
	Writable []string `json:"writable"`
	// ReadOnlyReason says why Writable is empty for a browser that is not the
	// chosen owner browser.
	ReadOnlyReason *string `json:"readOnlyReason"`
}

// Access is what the chosen owner browser, or any other one, may change: the
// keys of the closed list that this Core lists, or none.
func (g Groups) Access(chosen bool) Access {
	if !chosen {
		return Access{Writable: []string{}, ReadOnlyReason: new("local_cli_required")}
	}
	return Access{Writable: slices.DeleteFunc(slices.Clone(writable), func(key string) bool { _, ok := g.Setting(key); return !ok })}
}
