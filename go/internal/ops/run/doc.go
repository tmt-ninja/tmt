// Package run owns every goroutine of the Go tmt-ops port: the Core clock
// child's reader, the clock worker and the signals that stop it
// (cron_clock.rs). The loops themselves stay goroutine-free in
// internal/ops; this package starts and joins them.
package run
