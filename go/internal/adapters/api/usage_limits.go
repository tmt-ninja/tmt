package api

import (
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

const consumptionLimits = "consumption.limits"

// limitsProcessHome is the home native's ProviderEnvironment captures for
// the limits operation (api/consumption.rs limits :166-171): env::home_dir.
var limitsProcessHome = invoke.UserHomeDir

func consumptionLimitsDocument(root home.Root, now uint64) (any, *Fault) {
	userHome, err := limitsProcessHome()
	if err != nil {
		return nil, unavailable()
	}
	var configDir *string
	if path, present := invoke.LookupEnv("CLAUDE_CONFIG_DIR"); present {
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
	// Field order follows native api/consumption.rs limits.
	return struct {
		ObservedAtMs uint64 `json:"observedAtMs"`
		Accounts     []row  `json:"accounts"`
	}{now, accounts}, nil
}
