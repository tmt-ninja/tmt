package colabpage

import "errors"

// ErrAddressTaken reports an ID or a secret that another address has.
var ErrAddressTaken = errors.New("another address has this ID or secret")

// ErrPageTaken reports a page ID that the store has, or had.
var ErrPageTaken = errors.New("another page has or had this ID")

const (
	BrowserAddress = "browser"
	MCPAddress     = "mcp"
)

// Address lets whoever knows its secret view or edit one page. An ended one
// never comes back. Times are in milliseconds.
type Address struct {
	ID, Page string
	Edit     bool
	Kind     string
	Name     string // for MCP: who its comments are from
	Made     uint64
	Ended    uint64 // 0 while it is open
}
