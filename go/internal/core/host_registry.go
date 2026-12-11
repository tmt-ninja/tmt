package core

// registeredHosts is native tmt_core::host::register_external_hosts (host.rs
// EXTERNAL): the approved external host grammars of this process. The CLI
// sets it once at dispatch, before any goroutine starts, and it is read
// without locks afterwards. The package-level name and identity helpers
// consult it, as native HostKind::all() does; an explicit HostTargets value
// (its zero value is the built-in hosts) keeps its own set.
var registeredHosts *HostTargets

// RegisterExternalHosts records this process's approved host grammars. A
// second call is a programming error, as native AlreadyRegistered.
func RegisterExternalHosts(targets HostTargets) {
	if registeredHosts != nil {
		panic("core: external hosts are registered once per process")
	}
	registeredHosts = &targets
}

// RegisteredHostTargets is the process's registered grammars, or the built-in
// hosts before (or without) registration.
func RegisteredHostTargets() HostTargets {
	if registeredHosts == nil {
		return HostTargets{}
	}
	return *registeredHosts
}
