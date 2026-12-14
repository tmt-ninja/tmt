//go:build contextcapfixture

package exthooks

import "time"

// A parity fixture whose extension answers at once raises the cap past the
// hook's own budget, so a stalled test runner cannot cut that answer. Only
// such test builds set the tag. The shipped build keeps native's 300 ms,
// which TestCallerContextPublishesOnlyConsentedBoundedContribution covers.
func init() { contextDeadline = 10 * time.Second }
