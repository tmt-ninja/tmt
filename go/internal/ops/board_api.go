package ops

import "time"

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

// Members is the read-only member listing `tmt ls` prints.
func (b BoardAPI) Members() (any, *SquadError) { return b.API("board.members", Obj()) }

// LoadBoardConfig reads ops.toml at the path Core reports and takes the
// global theme, from board.config instead of a `config show` process.
func LoadBoardConfig(api BoardAPI) (*Config, *SquadError) {
	shown, err := api.API("board.config", Obj())
	if err != nil {
		return nil, err
	}
	return configFrom(shown)
}
