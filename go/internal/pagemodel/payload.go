package colabmodel

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	json "encoding/json/v2"
)

const MaxStatementPayloadBytes = 768 * 1024

type StatementMemberAdd struct {
	MemberID string         `json:"memberId"`
	Role     string         `json:"role"`
	SignKey  string         `json:"signKey"`
	EncKey   string         `json:"encKey"`
	Pages    jsontext.Value `json:"pages"`
}

type StatementMemberRemove struct {
	MemberID string         `json:"memberId"`
	Cuts     jsontext.Value `json:"cuts"`
}

type StatementMemberRole struct {
	MemberID string         `json:"memberId"`
	Role     string         `json:"role"`
	Cuts     jsontext.Value `json:"cuts"`
}

type StatementLinkAdd struct {
	LinkID      string         `json:"linkId"`
	Role        string         `json:"role"`
	LinkSignKey string         `json:"linkSignKey"`
	LinkEncKey  string         `json:"linkEncKey"`
	Pages       jsontext.Value `json:"pages"`
}

type StatementLinkRemove struct {
	LinkID string         `json:"linkId"`
	Cuts   jsontext.Value `json:"cuts"`
}

type StatementDeviceRevoke struct {
	DeviceID string         `json:"deviceId"`
	Cuts     jsontext.Value `json:"cuts"`
	Folds    jsontext.Value `json:"folds"`
}

// ListsFold reports whether an authenticated revoke retains this fold.
func (r StatementDeviceRevoke) ListsFold(hash [32]byte) bool {
	folds, err := decodeBoundedList(r.Folds, 512, decodePayloadString)
	if err != nil {
		return false
	}
	for _, raw := range folds {
		if key, err := payloadKey(raw); err == nil && key == hash {
			return true
		}
	}
	return false
}

type StatementBridgeAdd struct {
	MachineID      string         `json:"machineId"`
	MachineSignKey string         `json:"machineSignKey"`
	EncKey         string         `json:"encKey"`
	Pages          jsontext.Value `json:"pages"`
}

type StatementCut struct {
	PageID    string `json:"pageId"`
	Epoch     string `json:"epoch"`
	Namespace string `json:"namespace"`
	Cut       string `json:"cut"`
}

type BaselineDescriptor struct {
	PageID             string  `json:"pageId"`
	Epoch              string  `json:"epoch"`
	SourceDigest       string  `json:"sourceDigest"`
	BaselineCommitment string  `json:"baselineCommitment"`
	Title              *string `json:"title"`
	ObjectEnvelopeHash string  `json:"objectEnvelopeHash"`
	MembershipRevision string  `json:"membershipRevision"`
}

type StatementEpochAdvance struct {
	PageID   string             `json:"pageId"`
	Epoch    string             `json:"epoch"`
	Baseline BaselineDescriptor `json:"baseline"`
	Cuts     []StatementCut     `json:"-"`
	Wraps    []*WrapEnvelope    `json:"-"`
}

type epochAdvanceWire struct {
	StatementEpochAdvance
	Cuts  jsontext.Value `json:"cuts"`
	Wraps jsontext.Value `json:"wraps"`
}

type StatementPublishedKey struct {
	Epoch string `json:"epoch"`
	Key   string `json:"key"`
}

type StatementPageShare struct {
	PageID        string         `json:"pageId"`
	Mode          string         `json:"mode"`
	Epoch         string         `json:"epoch"`
	PublishedKeys jsontext.Value `json:"publishedKeys"`
}

type StatementPageHistory struct {
	PageID string `json:"pageId"`
	Mode   string `json:"mode"`
}

type StatementRetention struct {
	PageID string         `json:"pageId"`
	Days   jsontext.Value `json:"days"`
}

type StatementPage struct {
	PageID string `json:"pageId"`
}

func decodePayloadValue[T any](raw []byte) (T, error) {
	var value T
	if len(raw) > MaxStatementPayloadBytes || jsontext.Value(raw).Kind() != '{' ||
		json.Unmarshal(raw, &value, json.RejectUnknownMembers(true)) != nil {
		return value, ErrInvalid
	}
	return value, nil
}

func payloadKey(value string) ([32]byte, error) {
	raw, err := decodeBinary(value, 32)
	if err != nil || len(raw) != 32 {
		return [32]byte{}, ErrInvalid
	}
	return [32]byte(raw), nil
}

func decodePayloadString(raw []byte) (string, error) {
	var value *string
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return "", ErrInvalid
	}
	return *value, nil
}

func validRole(role string) bool {
	return role == "viewer" || role == "commenter" || role == "editor"
}

func validEnrollment(id, signing, encryption string, pages jsontext.Value) bool {
	key, signErr := payloadKey(signing)
	_, encErr := payloadKey(encryption)
	if !ValidGeneratedID(id) || signErr != nil || !ValidSigningKey(key[:]) || encErr != nil {
		return false
	}
	ids, err := decodeBoundedList(pages, 256, decodePayloadString)
	if err != nil {
		return false
	}
	_, err = encodeIDList(ids, false)
	return err == nil
}

func decodeStatementCuts(raw []byte) ([]StatementCut, error) {
	cuts, err := decodeBoundedList(raw, 512, decodePayloadValue[StatementCut])
	if err != nil {
		return nil, err
	}
	type cutKey struct {
		page, namespace, stream string
		epoch                   uint64
	}
	var prior cutKey
	for i, c := range cuts {
		epoch, epochErr := parseDecimal(c.Epoch, false)
		wire, wireErr := decodeBinary(c.Cut, 1024)
		cut, cutErr := DecodeStreamCut(wire)
		if !ValidGeneratedID(c.PageID) || epochErr != nil || wireErr != nil || cutErr != nil ||
			c.Namespace != cut.Namespace {
			return nil, ErrInvalid
		}
		current := cutKey{c.PageID, c.Namespace, cut.StreamID, epoch}
		order := cmp.Or(cmp.Compare(prior.page, current.page), cmp.Compare(prior.epoch, current.epoch),
			cmp.Compare(prior.namespace, current.namespace), cmp.Compare(prior.stream, current.stream))
		if i != 0 && order >= 0 {
			return nil, ErrInvalid
		}
		prior = current
	}
	return cuts, nil
}

func validRevokeFolds(raw jsontext.Value) bool {
	if raw == nil {
		return true
	}
	folds, err := decodeBoundedList(raw, 512, decodePayloadString)
	if err != nil {
		return false
	}
	var prior [32]byte
	for i, fold := range folds {
		key, err := payloadKey(fold)
		if err != nil || i != 0 && bytes.Compare(prior[:], key[:]) >= 0 {
			return false
		}
		prior = key
	}
	return true
}

func (b BaselineDescriptor) Validate() error {
	_, epochErr := parseDecimal(b.Epoch, false)
	_, revErr := parseDecimal(b.MembershipRevision, false)
	if !ValidGeneratedID(b.PageID) || epochErr != nil || revErr != nil || b.Title == nil {
		return ErrInvalid
	}
	for _, hash := range []string{b.SourceDigest, b.BaselineCommitment, b.ObjectEnvelopeHash} {
		if _, err := payloadKey(hash); err != nil {
			return err
		}
	}
	return nil
}

func DecodeBaseline(raw []byte) (BaselineDescriptor, error) {
	b, err := decodePayloadValue[BaselineDescriptor](raw)
	if err != nil {
		return BaselineDescriptor{}, err
	}
	return b, b.Validate()
}

func decodeEpochAdvance(raw []byte) (StatementEpochAdvance, error) {
	w, err := decodePayloadValue[epochAdvanceWire](raw)
	if err != nil {
		return StatementEpochAdvance{}, err
	}
	e := w.StatementEpochAdvance
	if e.Baseline.Validate() != nil || e.PageID != e.Baseline.PageID || e.Epoch != e.Baseline.Epoch {
		return StatementEpochAdvance{}, ErrInvalid
	}
	e.Cuts, err = decodeStatementCuts(w.Cuts)
	if err != nil {
		return StatementEpochAdvance{}, err
	}
	e.Wraps, err = decodeBoundedList(w.Wraps, 512, decodeWrapJSON)
	if err != nil {
		return StatementEpochAdvance{}, err
	}
	var prior WrapHeader
	for i, w := range e.Wraps {
		h, err := w.Header()
		if err != nil || h.Page != e.PageID || h.Epoch != e.Epoch || h.MembershipRevision != e.Baseline.MembershipRevision ||
			i != 0 && cmp.Or(cmp.Compare(prior.RecipientKind, h.RecipientKind), cmp.Compare(prior.RecipientID, h.RecipientID)) >= 0 {
			return StatementEpochAdvance{}, ErrInvalid
		}
		prior = h
	}
	return e, nil
}

func validPageShare(s StatementPageShare) bool {
	epoch, err := parseDecimal(s.Epoch, false)
	if !ValidGeneratedID(s.PageID) || err != nil || (s.Mode != "private" && s.Mode != "link" && s.Mode != "public") {
		return false
	}
	var keys []StatementPublishedKey
	if s.PublishedKeys != nil {
		keys, err = decodeBoundedList(s.PublishedKeys, 64, decodePayloadValue[StatementPublishedKey])
		if err != nil {
			return false
		}
	}
	var prior uint64
	for _, k := range keys {
		n, epochErr := parseDecimal(k.Epoch, false)
		_, keyErr := payloadKey(k.Key)
		if epochErr != nil || keyErr != nil || n <= prior || n > epoch {
			return false
		}
		prior = n
	}
	if s.Mode == "public" {
		return prior == epoch
	}
	return len(keys) == 0
}

// DecodeStatementPayload checks the strict wire schema of a signed operation.
// Applying the transition remains the caller's responsibility.
func DecodeStatementPayload(operation string, raw []byte) (any, error) {
	switch operation {
	case "member.add":
		v, err := decodePayloadValue[StatementMemberAdd](raw)
		if err == nil && validRole(v.Role) && validEnrollment(v.MemberID, v.SignKey, v.EncKey, v.Pages) {
			return v, nil
		}
	case "member.remove":
		v, err := decodePayloadValue[StatementMemberRemove](raw)
		if _, cutErr := decodeStatementCuts(v.Cuts); err == nil && cutErr == nil && ValidGeneratedID(v.MemberID) {
			return v, nil
		}
	case "member.role":
		v, err := decodePayloadValue[StatementMemberRole](raw)
		if _, cutErr := decodeStatementCuts(v.Cuts); err == nil && cutErr == nil && ValidGeneratedID(v.MemberID) && validRole(v.Role) {
			return v, nil
		}
	case "link.add":
		v, err := decodePayloadValue[StatementLinkAdd](raw)
		if err == nil && validRole(v.Role) && validEnrollment(v.LinkID, v.LinkSignKey, v.LinkEncKey, v.Pages) {
			return v, nil
		}
	case "link.remove":
		v, err := decodePayloadValue[StatementLinkRemove](raw)
		if _, cutErr := decodeStatementCuts(v.Cuts); err == nil && cutErr == nil && ValidGeneratedID(v.LinkID) {
			return v, nil
		}
	case "device.revoke":
		v, err := decodePayloadValue[StatementDeviceRevoke](raw)
		if _, cutErr := decodeStatementCuts(v.Cuts); err == nil && cutErr == nil && ValidGeneratedID(v.DeviceID) && validRevokeFolds(v.Folds) {
			return v, nil
		}
	case "bridge.add":
		v, err := decodePayloadValue[StatementBridgeAdd](raw)
		if err == nil && validEnrollment(v.MachineID, v.MachineSignKey, v.EncKey, v.Pages) {
			return v, nil
		}
	case "epoch.advance":
		return decodeEpochAdvance(raw)
	case "page.share":
		v, err := decodePayloadValue[StatementPageShare](raw)
		if err == nil && validPageShare(v) {
			return v, nil
		}
	case "page.history":
		v, err := decodePayloadValue[StatementPageHistory](raw)
		if err == nil && ValidGeneratedID(v.PageID) && (v.Mode == "shared" || v.Mode == "current") {
			return v, nil
		}
	case "retention.set":
		v, err := decodePayloadValue[StatementRetention](raw)
		if err == nil && ValidGeneratedID(v.PageID) {
			if bytes.Equal(v.Days, []byte("null")) {
				return v, nil
			}
			if n, err := parseDecimal(string(v.Days), false); err == nil && n <= MaxTimestamp {
				return v, nil
			}
		}
	case "page.archive", "page.unarchive", "page.delete":
		v, err := decodePayloadValue[StatementPage](raw)
		if err == nil && ValidGeneratedID(v.PageID) {
			return v, nil
		}
	}
	return nil, ErrInvalid
}
