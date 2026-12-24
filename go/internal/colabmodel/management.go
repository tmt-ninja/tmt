package colabmodel

import (
	"bytes"
	"crypto/sha256"
	"strconv"
)

const SpaceScopePage = "00000000-0000-4000-8000-000000000000"

type ManagementRequest struct {
	Space, Page, ExpectedRevision string
	OperationID, Operation        string
	Payload                       []byte
	SenderDevice                  string
	IssuedAt, ExpiresAt           uint64
}

func validStatementOperation(op string) bool {
	switch op {
	case "member.add", "member.remove", "member.role", "link.add", "link.remove",
		"device.revoke", "bridge.add", "epoch.advance", "page.share", "page.history",
		"retention.set", "page.archive", "page.unarchive", "page.delete":
		return true
	}
	return false
}

func validManagementScope(op, revision, page string) bool {
	switch op {
	case "member.add", "member.remove", "member.role":
		// Genesis and earlier signed logs still use these statement types.
		return false
	case "project.manage", "page.new", "template.default":
		return page == SpaceScopePage && revision == ""
	case "page.projects", "page.pin", "guest.read", "guest.invite", "guest.remove",
		"share.read", "share.start", "share.address", "share.copy", "share.end", "share.stop":
		return page != SpaceScopePage && revision == ""
	default:
		_, err := parseDecimal(revision, false)
		return validStatementOperation(op) && page != SpaceScopePage && err == nil
	}
}

// Encode binds the exact payload bytes. The caller checks its operation schema
// and owns expiry, replay prevention and authorization.
func (r ManagementRequest) Encode() ([]byte, error) {
	if !ValidSpaceID(r.Space) || !ValidGeneratedID(r.Page) || !ValidGeneratedID(r.OperationID) ||
		!ValidGeneratedID(r.SenderDevice) || !validManagementScope(r.Operation, r.ExpectedRevision, r.Page) ||
		r.ExpiresAt > MaxTimestamp || r.ExpiresAt <= r.IssuedAt || r.ExpiresAt-r.IssuedAt > 600_000 ||
		len(r.Payload) > 16*1024 {
		return nil, ErrInvalid
	}
	digest := sha256.Sum256(r.Payload)
	return frame([]byte("tmt-colab-management-v1"), []byte("1"), []byte(r.Space), []byte(r.Page),
		[]byte(r.ExpectedRevision), []byte(r.OperationID), []byte(r.Operation), digest[:],
		[]byte(r.SenderDevice), strconv.AppendUint(nil, r.IssuedAt, 10), strconv.AppendUint(nil, r.ExpiresAt, 10))
}

func DecodeManagement(raw, payload []byte) (ManagementRequest, error) {
	fields, err := splitFields(raw, 11, 1024)
	if err != nil || string(fields[0]) != "tmt-colab-management-v1" || string(fields[1]) != "1" ||
		len(payload) > 16*1024 {
		return ManagementRequest{}, ErrInvalid
	}
	issuedAt, issueErr := parseDecimal(string(fields[9]), true)
	expiresAt, expireErr := parseDecimal(string(fields[10]), true)
	if issueErr != nil || expireErr != nil {
		return ManagementRequest{}, ErrInvalid
	}
	r := ManagementRequest{
		Space: string(fields[2]), Page: string(fields[3]), ExpectedRevision: string(fields[4]),
		OperationID: string(fields[5]), Operation: string(fields[6]), Payload: bytes.Clone(payload),
		SenderDevice: string(fields[8]), IssuedAt: issuedAt, ExpiresAt: expiresAt,
	}
	if encoded, err := r.Encode(); err != nil || !bytes.Equal(encoded, raw) {
		return ManagementRequest{}, ErrInvalid
	}
	return r, nil
}
