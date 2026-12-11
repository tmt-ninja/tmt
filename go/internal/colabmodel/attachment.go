package colabmodel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	stdjson "encoding/json"
	json "encoding/json/v2"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	AttachmentDescriptorBytes = 2048
	AttachmentPlaintextBytes  = 8 * 1024 * 1024
	AttachmentPayloadBytes    = 12 * 1024 * 1024
	DocumentAttachments       = 128
	MessageAttachments        = 16
	AttachmentManifestBytes   = DocumentAttachments*AttachmentDescriptorBytes + 1024
	AttachmentReferenceBytes  = 2048
)

type AttachmentSource struct {
	Kind, SourceDigest            string
	WriterID, MessageID, Revision string
}

type documentAttachmentSource struct {
	Kind         string `json:"kind"`
	SourceDigest string `json:"sourceDigest"`
}

type messageAttachmentSource struct {
	Kind      string `json:"kind"`
	WriterID  string `json:"writerId"`
	MessageID string `json:"messageId"`
	Revision  string `json:"messageRevision"`
}

func (s *AttachmentSource) UnmarshalJSON(data []byte) error {
	var tag struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(data, &tag); err != nil {
		return ErrInvalid
	}
	switch tag.Kind {
	case "document":
		var wire documentAttachmentSource
		if err := json.Unmarshal(data, &wire, json.RejectUnknownMembers(true)); err != nil {
			return ErrInvalid
		}
		*s = AttachmentSource{Kind: wire.Kind, SourceDigest: wire.SourceDigest}
	case "message":
		var wire messageAttachmentSource
		if err := json.Unmarshal(data, &wire, json.RejectUnknownMembers(true)); err != nil {
			return ErrInvalid
		}
		*s = AttachmentSource{Kind: wire.Kind, WriterID: wire.WriterID, MessageID: wire.MessageID, Revision: wire.Revision}
	default:
		return ErrInvalid
	}
	return nil
}

func (s AttachmentSource) MarshalJSON() ([]byte, error) {
	switch s.Kind {
	case "document":
		return json.Marshal(documentAttachmentSource{s.Kind, s.SourceDigest})
	case "message":
		return json.Marshal(messageAttachmentSource{s.Kind, s.WriterID, s.MessageID, s.Revision})
	default:
		return nil, ErrInvalid
	}
}

func (s AttachmentSource) input() ([]byte, error) {
	switch s.Kind {
	case "document":
		if !ValidObjectID(s.SourceDigest) || s.WriterID != "" || s.MessageID != "" || s.Revision != "" {
			return nil, ErrInvalid
		}
		return frame([]byte(s.Kind), []byte(s.SourceDigest))
	case "message":
		if _, err := parseDecimal(s.Revision, false); err != nil ||
			!ValidGeneratedID(s.WriterID) || !ValidGeneratedID(s.MessageID) || s.SourceDigest != "" {
			return nil, ErrInvalid
		}
		return frame([]byte(s.Kind), []byte(s.WriterID), []byte(s.MessageID), []byte(s.Revision))
	default:
		return nil, ErrInvalid
	}
}

type AttachmentDescriptor struct {
	Version            uint8            `json:"version"`
	AttachmentID       string           `json:"attachmentId"`
	Space              string           `json:"space"`
	Page               string           `json:"page"`
	Epoch              string           `json:"epoch"`
	Namespace          string           `json:"namespace"`
	ObjectID           string           `json:"objectId"`
	AuthorDevice       string           `json:"authorDevice"`
	MembershipRevision string           `json:"membershipRevision"`
	Source             AttachmentSource `json:"source"`
	EnvelopeHash       string           `json:"envelopeHash"`
	Signature          string           `json:"signature"`
	PayloadSHA256      string           `json:"payloadSha256"`
	PayloadBytes       string           `json:"payloadBytes"`
	PlaintextBytes     string           `json:"plaintextBytes"`
	Filename           string           `json:"filename"`
	MediaType          string           `json:"mediaType"`
}

func ParseAttachmentDescriptor(raw []byte) (AttachmentDescriptor, error) {
	if len(raw) > AttachmentDescriptorBytes {
		return AttachmentDescriptor{}, ErrInvalid
	}
	return decodeAttachmentDescriptor(raw)
}

func decodeAttachmentDescriptor(raw []byte) (AttachmentDescriptor, error) {
	var d AttachmentDescriptor
	if json.Unmarshal(raw, &d, json.RejectUnknownMembers(true)) != nil {
		return AttachmentDescriptor{}, ErrInvalid
	}
	if err := d.Validate(); err != nil {
		return AttachmentDescriptor{}, err
	}
	return d, nil
}

// ValidAttachmentLabels only validates inert display labels.
func ValidAttachmentLabels(filename, mediaType string) bool {
	if len(filename) == 0 || len(filename) > 255 || !utf8.ValidString(filename) ||
		strings.ContainsFunc(filename, unicode.IsControl) || len(mediaType) == 0 || len(mediaType) > 128 {
		return false
	}
	left, right, ok := strings.Cut(mediaType, "/")
	if !ok || left == "" || right == "" {
		return false
	}
	for _, side := range []string{left, right} {
		for i := range len(side) {
			b := side[i]
			if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || strings.ContainsRune("!#$&^_.+-", rune(b))) {
				return false
			}
		}
	}
	return true
}

func (d AttachmentDescriptor) Context() ObjectContext {
	return ObjectContext{
		Space: d.Space, Page: d.Page, Epoch: d.Epoch, Kind: "asset", Namespace: d.Namespace,
		AuthorDevice: d.AuthorDevice, MembershipRevision: d.MembershipRevision, StreamSeq: "0",
	}
}

func (d AttachmentDescriptor) Validate() error {
	if d.Version != 1 || !ValidGeneratedID(d.AttachmentID) ||
		!ValidObjectID(d.EnvelopeHash) || !ValidObjectID(d.PayloadSHA256) ||
		!ValidAttachmentLabels(d.Filename, d.MediaType) {
		return ErrInvalid
	}
	h := ObjectHeader{Context: d.Context(), ObjectID: d.ObjectID}
	if _, err := h.Encode(); err != nil {
		return err
	}
	if _, err := d.Source.input(); err != nil ||
		!(d.Source.Kind == "document" && d.Namespace == "content" || d.Source.Kind == "message" && d.Namespace == "own") {
		return ErrInvalid
	}
	signature, sigErr := decodeBinary(d.Signature, 64)
	payload, payloadErr := parseDecimal(d.PayloadBytes, false)
	plain, plainErr := parseDecimal(d.PlaintextBytes, true)
	if sigErr != nil || len(signature) != 64 || payloadErr != nil || payload > AttachmentPayloadBytes ||
		plainErr != nil || plain > AttachmentPlaintextBytes {
		return ErrInvalid
	}
	if canonical, err := json.Marshal(d); err != nil || len(canonical) > AttachmentDescriptorBytes {
		return ErrInvalid
	}
	return nil
}

func (d AttachmentDescriptor) JSON() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(d)
}

func (d AttachmentDescriptor) Input() ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	source, err := d.Source.input()
	if err != nil {
		return nil, err
	}
	return frame([]byte("tmt-colab-attachment-v1"), []byte("1"), []byte(d.AttachmentID),
		[]byte(d.Space), []byte(d.Page), []byte(d.Epoch), []byte(d.Namespace), []byte(d.ObjectID),
		[]byte(d.AuthorDevice), []byte(d.MembershipRevision), source, []byte(d.EnvelopeHash),
		[]byte(d.Signature), []byte(d.PayloadSHA256), []byte(d.PayloadBytes), []byte(d.PlaintextBytes),
		[]byte(d.Filename), []byte(d.MediaType))
}

func (d AttachmentDescriptor) Hash() ([32]byte, error) {
	input, err := d.Input()
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(input), nil
}

// Open checks the descriptor against the exact admitted creator context and bytes.
func (d AttachmentDescriptor) Open(payload []byte, admitted ObjectContext, secret, public [32]byte) ([]byte, error) {
	if err := d.Validate(); err != nil || d.Context() != admitted {
		return nil, ErrInvalid
	}
	payloadBytes, _ := parseDecimal(d.PayloadBytes, false)
	if uint64(len(payload)) != payloadBytes {
		return nil, ErrInvalid
	}
	sum := sha256.Sum256(payload)
	if hex.EncodeToString(sum[:]) != d.PayloadSHA256 {
		return nil, ErrInvalid
	}
	parse := ParseObjectJSON
	if bytes.HasPrefix(payload, []byte(objectMagic)) {
		parse = ParseObjectBytes
	}
	envelope, err := parse(payload)
	if err != nil {
		return nil, err
	}
	plaintextBytes, _ := parseDecimal(d.PlaintextBytes, true)
	if uint64(len(envelope.ciphertext)) != plaintextBytes+objectTagSize {
		return nil, ErrInvalid
	}
	h, err := envelope.Header()
	if err != nil || h.ObjectID != d.ObjectID || h.Context != admitted {
		return nil, ErrInvalid
	}
	hash, err := envelope.Hash()
	if err != nil || hex.EncodeToString(hash[:]) != d.EnvelopeHash ||
		binaryEncoding.EncodeToString(envelope.signature[:]) != d.Signature {
		return nil, ErrInvalid
	}
	plain, err := envelope.OpenObject(admitted, secret, public)
	if err != nil {
		return nil, err
	}
	if uint64(len(plain)) != plaintextBytes {
		clear(plain)
		return nil, ErrInvalid
	}
	return plain, nil
}

func validateAttachments(values []AttachmentDescriptor, limit int, space, page string) error {
	if len(values) > limit {
		return ErrInvalid
	}
	ids := make(map[string]struct{}, len(values))
	for _, d := range values {
		if err := d.Validate(); err != nil || space != "" && (d.Space != space || d.Page != page) {
			return ErrInvalid
		}
		if _, exists := ids[d.AttachmentID]; exists {
			return ErrInvalid
		}
		ids[d.AttachmentID] = struct{}{}
	}
	return nil
}

// decodeBoundedList refuses a null or over-cap array before it appends a new element.
func decodeBoundedList[T any](raw []byte, limit int, parse func([]byte) (T, error)) ([]T, error) {
	d := stdjson.NewDecoder(bytes.NewReader(raw))
	token, err := d.Token()
	if err != nil || token != stdjson.Delim('[') {
		return nil, ErrInvalid
	}
	out := make([]T, 0)
	for d.More() {
		if len(out) >= limit {
			return nil, ErrInvalid
		}
		var entry stdjson.RawMessage
		if err := d.Decode(&entry); err != nil {
			return nil, ErrInvalid
		}
		value, err := parse(entry)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	if token, err := d.Token(); err != nil || token != stdjson.Delim(']') || d.InputOffset() != int64(len(bytes.TrimRight(raw, " \t\r\n"))) {
		return nil, ErrInvalid
	}
	return out, nil
}
