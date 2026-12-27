package colabmodel

import (
	"encoding/hex"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"slices"
)

// DocumentAttachmentChange changes the immutable descriptors under meta.attachments.
type DocumentAttachmentChange struct {
	Set    []AttachmentDescriptor `json:"set,omitempty"`
	Remove []string               `json:"remove,omitempty"`
}

func ParseDocumentAttachmentChange(raw []byte) (DocumentAttachmentChange, error) {
	var wire struct {
		Set    jsontext.Value `json:"set"`
		Remove jsontext.Value `json:"remove"`
	}
	if jsontext.Value(raw).Kind() != '{' || json.Unmarshal(raw, &wire, json.RejectUnknownMembers(true)) != nil {
		return DocumentAttachmentChange{}, ErrInvalid
	}
	var result DocumentAttachmentChange
	var err error
	if wire.Set != nil {
		result.Set, err = decodeBoundedList(wire.Set, DocumentAttachments, decodeAttachmentDescriptor)
		if err != nil {
			return DocumentAttachmentChange{}, err
		}
	}
	if wire.Remove != nil {
		result.Remove, err = decodeBoundedList(wire.Remove, DocumentAttachments, func(raw []byte) (string, error) {
			var id *string
			if err := json.Unmarshal(raw, &id); err != nil || id == nil {
				return "", ErrInvalid
			}
			return *id, nil
		})
		if err != nil {
			return DocumentAttachmentChange{}, err
		}
	}
	return result, nil
}

func (c DocumentAttachmentChange) Validate(source [32]byte) error {
	if len(c.Set) > DocumentAttachments || len(c.Remove) > DocumentAttachments {
		return ErrInvalid
	}
	digest := hex.EncodeToString(source[:])
	ids := make(map[string]struct{}, len(c.Set)+len(c.Remove))
	for _, d := range c.Set {
		_, used := ids[d.AttachmentID]
		if err := d.Validate(); err != nil || used || d.Namespace != "content" ||
			d.Source.Kind != "document" || d.Source.SourceDigest != digest {
			return ErrInvalid
		}
		ids[d.AttachmentID] = struct{}{}
	}
	for _, id := range c.Remove {
		_, used := ids[id]
		if !ValidGeneratedID(id) || used {
			return ErrInvalid
		}
		ids[id] = struct{}{}
	}
	return nil
}

// Apply preserves existing order and appends additions after processing removals.
func (c DocumentAttachmentChange) Apply(current []AttachmentDescriptor) ([]AttachmentDescriptor, error) {
	out := slices.Clone(current)
	for _, id := range c.Remove {
		before := len(out)
		out = slices.DeleteFunc(out, func(d AttachmentDescriptor) bool { return d.AttachmentID == id })
		if before != len(out)+1 {
			return nil, ErrInvalid
		}
	}
	for _, d := range c.Set {
		i := slices.IndexFunc(out, func(existing AttachmentDescriptor) bool { return existing.AttachmentID == d.AttachmentID })
		switch {
		case i < 0:
			out = append(out, d)
		case out[i] != d:
			return nil, ErrInvalid
		}
	}
	if err := validateAttachments(out, DocumentAttachments, "", ""); err != nil {
		return nil, err
	}
	return out, nil
}

// ValidDocumentAttachments admits a page's stored `meta.attachments` list:
// at most DocumentAttachments valid descriptors with distinct IDs, in any
// space and page.
func ValidDocumentAttachments(raw []byte) bool {
	list, err := decodeBoundedList(raw, DocumentAttachments, decodeAttachmentDescriptor)
	return err == nil && validateAttachments(list, DocumentAttachments, "", "") == nil
}

// ValidMessageAttachments admits a comment's attachment list: at most
// MessageAttachments valid descriptors with distinct IDs, all of the given
// space and page.
func ValidMessageAttachments(raw []byte, space, page string) bool {
	list, err := decodeBoundedList(raw, MessageAttachments, decodeAttachmentDescriptor)
	return err == nil && validateAttachments(list, MessageAttachments, space, page) == nil
}

// ParseDocumentAttachments reads a page's stored `meta.attachments` list.
func ParseDocumentAttachments(raw []byte) ([]AttachmentDescriptor, error) {
	list, err := decodeBoundedList(raw, DocumentAttachments, decodeAttachmentDescriptor)
	if err != nil {
		return nil, err
	}
	if err = validateAttachments(list, DocumentAttachments, "", ""); err != nil {
		return nil, err
	}
	return list, nil
}
