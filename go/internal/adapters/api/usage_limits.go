package api

import (
	"os"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const consumptionLimits = "consumption.limits"

func consumptionLimitsDocument(root home.Root, now uint64) (any, *Fault) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return nil, unavailable()
	}
	var configDir *string
	if path, present := os.LookupEnv("CLAUDE_CONFIG_DIR"); present {
		configDir = &path
	}
	type row struct {
		Driver core.DriverName `json:"driver"`
		claude.AccountLimit
	}
	limits := claude.ReadAccountLimits(root, userHome, configDir, now)
	accounts := make([]row, 0, len(limits))
	for _, limit := range limits {
		accounts = append(accounts, row{Driver: core.DriverClaude, AccountLimit: limit})
	}
	return map[string]any{"observedAtMs": now, "accounts": accounts}, nil
}
