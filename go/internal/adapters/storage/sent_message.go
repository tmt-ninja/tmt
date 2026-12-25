package storage

import "github.com/tmt-ninja/tmt/go/internal/core"

// recordSentMessage gives a message its one place in the recipient's timeline,
// in the transaction that stores the message. What happens to it later changes
// this entry and never adds a second one. A person has no such timeline.
func recordSentMessage(r records, attempt core.RequestAttempt) error {
	if attempt.Kind != core.RequestKindRequest || attempt.Recipient == nil {
		return nil
	}
	person, err := digestIsUser(r, *attempt.Recipient)
	if err != nil || person {
		return err
	}
	_, err = r.exec(`INSERT INTO capture_entries(identity_id,kind,request_id,source,delivery,created_ms)
		VALUES(?,'input',?,'incoming','pending',?)`, *attempt.Recipient, attempt.RequestID, attempt.PreparedAtMs)
	return err
}
