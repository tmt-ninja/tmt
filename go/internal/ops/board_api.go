package ops

import (
	"slices"
	"strings"
	"time"
)

// boardOperations are the read-only board API operations Ops needs from
// Core (#7789, #7821). An older Core refuses them as API_INPUT_INVALID.
var boardOperations = []string{"board.config", "board.rooms", "board.inbox", "board.members"}

// RequireBoardAPI fails when this Core lacks an operation Ops needs, naming
// its version and the upgrade, so a board never opens on reads that cannot
// succeed.
func RequireBoardAPI(core *Core) *SquadError {
	capabilities, err := core.API("capabilities", Obj())
	if err != nil {
		return err
	}
	offered, _ := Arr(Path(capabilities, "operations"))
	var missing []string
	for _, operation := range boardOperations {
		if !slices.Contains(offered, any(operation)) {
			missing = append(missing, operation)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	version, versionErr := core.Text("--version")
	version = strings.TrimSpace(version)
	if versionErr != nil || version == "" {
		version = "(version unknown)"
	}
	return hintedError("SQUAD_CORE_TOO_OLD",
		"tmt "+version+" is too old for Ops: it lacks "+strings.Join(missing, ", ")+".", " ",
		"Run: tmt upgrade --channel alpha")
}

// jobRuleRefusal replaces a Core's bare rejection of a checked job write when
// that Core predates the job rule. Nothing is written another way.
func (c *Core) jobRuleRefusal(err *SquadError) *SquadError {
	if err == nil || err.Code != "API_INPUT_INVALID" {
		return err
	}
	capabilities, probeErr := c.API("capabilities", Obj())
	if probeErr != nil {
		return err
	}
	if offered, _ := Arr(Path(capabilities, "operations")); slices.Contains(offered, any("orchestration.job.hold")) {
		return err
	}
	return hintedError("SQUAD_CORE_TOO_OLD",
		"tmt is too old to check who may change a job; nothing was changed.", " ",
		"Run: tmt upgrade --channel alpha")
}

// boardRefusal names the upgrade when Core refused a board operation
// because it does not have it; any other failure stays as it was.
func (c *Core) boardRefusal(operation string, err *SquadError) *SquadError {
	// A context hook has no place for interactive upgrade advice. Do not
	// launch a version probe inside its shared deadline on older Core.
	if !c.deadline.IsZero() || err == nil || err.Code != "API_INPUT_INVALID" || !strings.HasPrefix(operation, "board.") {
		return err
	}
	if tooOld := RequireBoardAPI(c); tooOld != nil && tooOld.Code == "SQUAD_CORE_TOO_OLD" {
		return tooOld
	}
	return err
}

// BoardAPI is what the board's reads may call: versioned `tmt api`
// requests on the read lane's session. It has no JSON or exec method, so a
// read written against it cannot fork a tmt process (#7784).
type BoardAPI struct{ core *Core }

// BoardAPI is the read-only request surface of this Core (the read lane's
// reader keeps one session for all of them).
func (c *Core) BoardAPI() BoardAPI { return BoardAPI{core: c} }

// API is one versioned request.
func (b BoardAPI) API(operation string, input any) (any, *SquadError) {
	return b.core.API(operation, input)
}

// APIWithin is one versioned request with its own deadline.
func (b BoardAPI) APIWithin(operation string, input any, within time.Duration) (any, *SquadError) {
	return b.core.APIWithin(operation, input, within)
}

// LoadBoardConfig reads ops.toml at the path Core reports and takes the
// global theme, from board.config instead of a `config show` process.
func LoadBoardConfig(api BoardAPI) (*Config, *SquadError) {
	shown, err := api.API("board.config", Obj())
	if err != nil {
		return nil, err
	}
	return configFrom(shown)
}
