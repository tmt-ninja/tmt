//go:build race

package cli

// Scale only the enclosing fixture context. Readiness checks and driver
// operations keep their own limits under instrumentation.
const privateFixtureTimeoutScale = 2
