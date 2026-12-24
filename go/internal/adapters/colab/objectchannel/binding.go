package objectchannel

import (
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

// Upload is the retained original. No authorization decision or filename
// crosses the wire. A resumed transfer keeps its original policy bytes.
type Upload struct {
	descriptor model.AttachmentDescriptor
	base       string
	begin      wire.BeginInput
}

type uploadPolicy struct {
	Version        int                    `json:"version"`
	Space          string                 `json:"space"`
	Page           string                 `json:"page"`
	Epoch          string                 `json:"epoch"`
	Target         model.AttachmentSource `json:"target"`
	AttachmentID   string                 `json:"attachmentId"`
	DescriptorHash string                 `json:"descriptorHash"`
	ObjectID       string                 `json:"objectId"`
	EnvelopeHash   string                 `json:"envelopeHash"`
	PayloadSHA256  string                 `json:"payloadSha256"`
	PayloadBytes   string                 `json:"payloadBytes"`
	PlaintextBytes string                 `json:"plaintextBytes"`
}

func object(d model.AttachmentDescriptor, policy wire.Policy) (wire.Retained, error) {
	if d.Validate() != nil {
		return wire.Retained{}, ErrInvalid
	}
	ns, err := model.AttachmentNamespace(d.Space, d.Page)
	if err != nil {
		return wire.Retained{}, err
	}
	key, err := wire.ParseSha256Hex(d.ObjectID)
	if err != nil {
		return wire.Retained{}, err
	}
	digest, err := wire.ParseSha256Hex(d.PayloadSHA256)
	if err != nil {
		return wire.Retained{}, err
	}
	size, err := strconv.ParseUint(d.PayloadBytes, 10, 64)
	if err != nil || size == 0 || size > wire.PayloadBytes {
		return wire.Retained{}, ErrInvalid
	}
	return wire.Retained{Namespace: ns, OpaqueKey: wire.Bytes32(key), PayloadSHA256: digest, PayloadBytes: size, Policy: policy}, nil
}

func Freeze(d model.AttachmentDescriptor, base, transfer string) (Upload, error) {
	hash, err := d.Hash()
	suffix, ok := strings.CutPrefix(base, "v1:")
	if err != nil || !ok || !model.ValidObjectID(suffix) {
		return Upload{}, ErrInvalid
	}
	id, err := wire.ParseUuid4(transfer)
	if err != nil {
		return Upload{}, ErrInvalid
	}
	raw, err := json.Marshal(uploadPolicy{1, d.Space, d.Page, d.Epoch, d.Source, d.AttachmentID, hex.EncodeToString(hash[:]), d.ObjectID, d.EnvelopeHash, d.PayloadSHA256, d.PayloadBytes, d.PlaintextBytes})
	if err != nil {
		return Upload{}, err
	}
	policy, err := wire.NewPolicy(raw)
	if err != nil {
		return Upload{}, err
	}
	obj, err := object(d, policy)
	if err != nil {
		return Upload{}, err
	}
	return Upload{d, base, wire.BeginInput{TransferID: id, Namespace: obj.Namespace, OpaqueKey: obj.OpaqueKey, Policy: policy, PayloadSHA256: obj.PayloadSHA256, PayloadBytes: obj.PayloadBytes}}, nil
}

func readObject(d model.AttachmentDescriptor, epoch string, selector model.AttachmentSelector) (wire.Retained, error) {
	ref, err := selector.JSON()
	hash, hashErr := d.Hash()
	n, numErr := strconv.ParseUint(epoch, 10, 64)
	if err != nil || hashErr != nil || numErr != nil || n == 0 || strconv.FormatUint(n, 10) != epoch || selector.AttachmentID != d.AttachmentID || selector.DescriptorHash != hex.EncodeToString(hash[:]) {
		return wire.Retained{}, ErrInvalid
	}
	raw, err := json.Marshal(struct {
		Version   int             `json:"version"`
		Space     string          `json:"space"`
		Page      string          `json:"page"`
		Epoch     string          `json:"epoch"`
		Reference json.RawMessage `json:"reference"`
	}{1, d.Space, d.Page, epoch, ref})
	if err != nil {
		return wire.Retained{}, err
	}
	policy, err := wire.NewPolicy(raw)
	if err != nil {
		return wire.Retained{}, err
	}
	return object(d, policy)
}

// Object is the ID of the sealed bytes.
func (u Upload) Object() string { return u.descriptor.ObjectID }

func (u Upload) retained() wire.Retained {
	b := u.begin
	return wire.Retained{Namespace: b.Namespace, OpaqueKey: b.OpaqueKey, Policy: b.Policy, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes}
}
func (u Upload) status() wire.StatusInput {
	return wire.StatusInput{TransferID: u.begin.TransferID, Namespace: u.begin.Namespace, Policy: u.begin.Policy}
}
func (u Upload) receipt() wire.Committed {
	b := u.begin
	return wire.Committed{OpaqueKey: b.OpaqueKey, PayloadSHA256: b.PayloadSHA256, PayloadBytes: b.PayloadBytes}
}

func (u Upload) input(call wire.Call) (wire.AdmitInput, error) {
	id := u.begin.TransferID
	switch x := call.(type) {
	case wire.BeginInput:
		if x == u.begin {
			return x, nil
		}
	case wire.StatusInput:
		if x == u.status() {
			return x, nil
		}
	case wire.PartInput:
		if x.TransferID == id && x.Bytes.Len() > 0 {
			return wire.PartAdmit{TransferID: id, Index: x.Index, Length: uint32(x.Bytes.Len()), Retained: u.retained()}, nil
		}
	case wire.CommitInput:
		if x.TransferID == id {
			return wire.CommitAdmit{TransferID: id, Retained: u.retained()}, nil
		}
	case wire.DiscardInput:
		if x.TransferID == id {
			return wire.DiscardAdmit{TransferID: id, Retained: u.retained()}, nil
		}
	}
	return nil, ErrInvalid
}
