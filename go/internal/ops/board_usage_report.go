package ops

// heldUsageReport is the usage report the board last received
// (usage_report.rs): the reader and its other sections join with the
// usage report port; the board draws the window's exchange traffic.
type heldUsageReport struct {
	since        TokRange
	observedAtMS uint64
	exchange     *exchangeTraffic
}

// reportFor is view_for: the held report only for the range it answers.
func (a *boardApp) reportFor(since TokRange) *heldUsageReport {
	if a.usageReport != nil && a.usageReport.since == since {
		return a.usageReport
	}
	return nil
}
