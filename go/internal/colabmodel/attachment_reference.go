package colabmodel

import (
	"encoding/hex"
	json "encoding/json/v2"
	"strings"
)

type AttachmentPublication struct {
	Version            uint8            `json:"version"`
	Kind               string           `json:"kind"`
	SpaceID            string           `json:"spaceId"`
	PageID             string           `json:"pageId"`
	Epoch              string           `json:"epoch"`
	SenderDevice       string           `json:"senderDevice"`
	MembershipRevision string           `json:"membershipRevision"`
	AttachmentID       string           `json:"attachmentId"`
	DescriptorHash     string           `json:"descriptorHash"`
	Source             AttachmentSource `json:"source"`
	BaseRevision       string           `json:"baseRevision"`
}

func validAttachmentRevision(value string) bool {
	hash, ok := strings.CutPrefix(value, "v1:")
	return ok && ValidObjectID(hash)
}

func ParseAttachmentPublication(raw []byte) (AttachmentPublication, error) {
	var p AttachmentPublication
	if len(raw) > AttachmentReferenceBytes || json.Unmarshal(raw, &p, json.RejectUnknownMembers(true)) != nil {
		return AttachmentPublication{}, ErrInvalid
	}
	if err := p.Validate(); err != nil {
		return AttachmentPublication{}, err
	}
	return p, nil
}

func (p AttachmentPublication) Validate() error {
	_, epochErr := parseDecimal(p.Epoch, false)
	_, revisionErr := parseDecimal(p.MembershipRevision, false)
	if p.Version != 1 || p.Kind != "attachment-publication" || !ValidSpaceID(p.SpaceID) ||
		!ValidGeneratedID(p.PageID) || !ValidGeneratedID(p.SenderDevice) || !ValidGeneratedID(p.AttachmentID) ||
		!ValidObjectID(p.DescriptorHash) || !validAttachmentRevision(p.BaseRevision) ||
		epochErr != nil || revisionErr != nil {
		return ErrInvalid
	}
	if _, err := p.Source.input(); err != nil {
		return err
	}
	if raw, err := json.Marshal(p); err != nil || len(raw) > AttachmentReferenceBytes {
		return ErrInvalid
	}
	return nil
}

func (p AttachmentPublication) Matches(d AttachmentDescriptor) error {
	if err := p.Validate(); err != nil {
		return err
	}
	hash, err := d.Hash()
	if err != nil || p.SpaceID != d.Space || p.PageID != d.Page || p.Epoch != d.Epoch ||
		p.SenderDevice != d.AuthorDevice || p.MembershipRevision != d.MembershipRevision ||
		p.AttachmentID != d.AttachmentID || p.Source != d.Source || p.DescriptorHash != hex.EncodeToString(hash[:]) {
		return ErrInvalid
	}
	return nil
}

type AttachmentSelector struct {
	Kind, AttachmentID, DescriptorHash   string
	ContentRevision                      string
	WriterID, MessageID, MessageRevision string
}

type documentSelector struct {
	Kind            string `json:"kind"`
	AttachmentID    string `json:"attachmentId"`
	DescriptorHash  string `json:"descriptorHash"`
	ContentRevision string `json:"contentRevision"`
}

type messageSelector struct {
	Kind            string `json:"kind"`
	WriterID        string `json:"writerId"`
	MessageID       string `json:"messageId"`
	MessageRevision string `json:"messageRevision"`
	AttachmentID    string `json:"attachmentId"`
	DescriptorHash  string `json:"descriptorHash"`
}

func ParseAttachmentSelector(raw []byte) (AttachmentSelector, error) {
	var tag struct {
		Kind string `json:"kind"`
	}
	if len(raw) > AttachmentReferenceBytes || json.Unmarshal(raw, &tag) != nil {
		return AttachmentSelector{}, ErrInvalid
	}
	var result AttachmentSelector
	switch tag.Kind {
	case "document-current":
		var d documentSelector
		if err := json.Unmarshal(raw, &d, json.RejectUnknownMembers(true)); err != nil {
			return AttachmentSelector{}, ErrInvalid
		}
		result = AttachmentSelector{Kind: d.Kind, AttachmentID: d.AttachmentID,
			DescriptorHash: d.DescriptorHash, ContentRevision: d.ContentRevision}
	case "message":
		var m messageSelector
		if err := json.Unmarshal(raw, &m, json.RejectUnknownMembers(true)); err != nil {
			return AttachmentSelector{}, ErrInvalid
		}
		result = AttachmentSelector{Kind: m.Kind, AttachmentID: m.AttachmentID, DescriptorHash: m.DescriptorHash,
			WriterID: m.WriterID, MessageID: m.MessageID, MessageRevision: m.MessageRevision}
	default:
		return AttachmentSelector{}, ErrInvalid
	}
	if _, err := result.JSON(); err != nil {
		return AttachmentSelector{}, err
	}
	return result, nil
}

func (s AttachmentSelector) JSON() ([]byte, error) {
	if !ValidGeneratedID(s.AttachmentID) || !ValidObjectID(s.DescriptorHash) {
		return nil, ErrInvalid
	}
	switch s.Kind {
	case "document-current":
		if !validAttachmentRevision(s.ContentRevision) || s.WriterID != "" || s.MessageID != "" || s.MessageRevision != "" {
			return nil, ErrInvalid
		}
		return json.Marshal(documentSelector{s.Kind, s.AttachmentID, s.DescriptorHash, s.ContentRevision})
	case "message":
		if _, err := parseDecimal(s.MessageRevision, false); err != nil || s.ContentRevision != "" ||
			!ValidGeneratedID(s.WriterID) || !ValidGeneratedID(s.MessageID) {
			return nil, ErrInvalid
		}
		return json.Marshal(messageSelector{s.Kind, s.WriterID, s.MessageID, s.MessageRevision, s.AttachmentID, s.DescriptorHash})
	default:
		return nil, ErrInvalid
	}
}
