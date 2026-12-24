package api

import "github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"

const opsDriverModels = "drivers.models"

type opsDriverChoices struct {
	Driver  string   `json:"driver"`
	Source  string   `json:"source"`
	Models  []string `json:"models"`
	Efforts []string `json:"efforts"`
}

// Native api/drivers.rs lists first-party runtime drivers in driver-name order.
func respondOpsDriverModels() (any, *Fault) {
	models, fromProvider, err := codex.LaunchModels()
	if err != nil {
		return nil, unavailable()
	}
	source := "fallback"
	if fromProvider {
		source = "provider"
	}
	return struct {
		Drivers []opsDriverChoices `json:"drivers"`
	}{Drivers: []opsDriverChoices{
		{Driver: "agy", Source: "fallback", Models: []string{}, Efforts: []string{}},
		{
			Driver: "claude", Source: "fallback",
			Models: []string{
				"fable", "opus", "sonnet", "haiku",
				"claude-fable-5-2", "claude-opus-5-6", "claude-sonnet-5-6", "claude-haiku-5-5",
				"claude-fable-5-1", "claude-opus-5-5", "claude-sonnet-5-5",
			},
			Efforts: []string{"low", "medium", "high", "xhigh", "max"},
		},
		{Driver: "codex", Source: source, Models: models, Efforts: []string{"low", "medium", "high", "xhigh", "max", "ultra"}},
		{Driver: "pi", Source: "fallback", Models: []string{}, Efforts: []string{}},
	}}, nil
}
