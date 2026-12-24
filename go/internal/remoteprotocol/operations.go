package remoteprotocol

// OperationClass is the journal class an admitted operation declares. Wire
// input never supplies a class.
type OperationClass int

const (
	ClassRead OperationClass = iota
	ClassRecoveryObservation
	ClassEffect
	ClassControl
)

// Operation is one remotely callable operation: its name, journal class and
// the grant scope it needs ("" when any admitted session may call it).
type Operation struct {
	Name  string
	Class OperationClass
	Scope string
}

// Operations is the registry of remotely callable names. A name absent here
// is refused before any effect, whatever the device's scopes.
var Operations = []Operation{
	{"capabilities", ClassRead, ""},
	{"subscribe", ClassControl, ""},
	{"ack", ClassControl, ""},
	{"remote.settings.show", ClassRead, ""},
	{"remote.settings.set", ClassEffect, ""},
	{"remote.devices.list", ClassRead, ""},
	{"remote.devices.rename", ClassEffect, ""},
	{"remote.devices.revoke", ClassEffect, ""},
	{"remote.devices.talk", ClassEffect, ""},
	{"remote.devices.remove-others.preview", ClassRead, ""},
	{"remote.devices.remove-others", ClassEffect, ""},
	{"remote.management.operation", ClassRead, ""},
	{"remote.members.list", ClassRead, ""},
	{"remote.members.summary", ClassRead, ""},
	{"remote.members.machines", ClassRead, ""},
	{"remote.members.rename", ClassEffect, ""},
	{"remote.members.sending", ClassEffect, ""},
	{"remote.members.revoke", ClassEffect, ""},
	{"remote.name.set", ClassEffect, ""},
	// Core's own settings, for the owner browser alone; the operation owner
	// checks that and its closed list before Core is asked to change one.
	{"core.settings.show", ClassRead, ""},
	{"core.settings.set", ClassEffect, ""},
	{"agents.list", ClassRead, "agents.read"},
	{"identities.status", ClassRead, "status.read"},
	{"check", ClassRead, "check.read"},
	{"dispatch.create", ClassEffect, "talk"},
	{"dispatch.show", ClassRead, "talk"},
	{"operation.show", ClassRecoveryObservation, "talk"},
	{"requests.show", ClassRead, "results.read"},
	{"requests.sendNow", ClassEffect, "talk"},
	{"result", ClassRead, "results.read"},
	// The person's own answer to a line an agent asked to type: the owner's
	// browser alone, which the operation owner checks before Core is asked.
	{"terminalSends.list", ClassRead, "talk"},
	{"terminalSends.answer", ClassEffect, "talk"},
}

// LookupOperation returns the registered operation with exactly this name.
func LookupOperation(name string) (Operation, bool) {
	for _, operation := range Operations {
		if operation.Name == name {
			return operation, true
		}
	}
	return Operation{}, false
}
