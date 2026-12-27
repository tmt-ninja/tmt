package pagerecord

import (
	"crypto/sha256"
	"errors"
	"strings"
)

// ErrAddressTaken reports an ID or a secret that another address has.
var ErrAddressTaken = errors.New("another address has this ID or secret")

// ErrPageTaken reports a page ID that the store has, or had.
var ErrPageTaken = errors.New("another page has or had this ID")

const (
	BrowserAddress = "browser"
	MCPAddress     = "mcp"
	// PersonAddress opens a page to one person who signed in before the service.
	// It has no secret: PersonHash stands in its place.
	PersonAddress = "person"
)

// PersonHash is how a service knows the person who signs in with this address.
// Another person has another one, so nobody takes over what somebody else had.
func PersonHash(person string) [32]byte {
	return sha256.Sum256([]byte("tmt-colab-person-v1\n" + strings.ToLower(person)))
}

// Address lets whoever knows its secret view or edit one page. An ended one
// never comes back. Times are in milliseconds.
type Address struct {
	ID, Page string
	Edit     bool
	Kind     string
	Name     string // for MCP and a person: who its comments are from
	Made     uint64
	Ended    uint64 // 0 while it is open
}
