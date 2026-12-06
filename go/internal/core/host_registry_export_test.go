package core

// resetRegisteredHostsForTest lets a core test register without depending on
// another test's registration. It is never part of a production build.
func resetRegisteredHostsForTest() { registeredHosts = nil }
