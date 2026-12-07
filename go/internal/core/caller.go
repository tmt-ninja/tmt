package core

// HostAttribution is native driver/caller.rs HostAttribution: whether a
// recognized runtime's host proves which agent invoked a command.
type HostAttribution uint8

const (
	HostIndependent HostAttribution = iota + 1
	// HostAmbiguous is a shared host (for example Codex's app-server), whose
	// inherited pane belongs to no single agent.
	HostAmbiguous
)

// PermitsHostFallback is native RuntimeCaller::permits_host_fallback: only an
// independent host may fall back to the caller's inherited pane.
func (h HostAttribution) PermitsHostFallback() bool {
	return h == HostIndependent
}
