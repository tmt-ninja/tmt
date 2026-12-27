package colabmodel

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	json "encoding/json/v2"
	"strconv"
	"strings"
)

type PublicationHead struct {
	Revision      string `json:"revision"`
	StatementHash string `json:"statementHash"`
}
type PublicationEntry struct {
	Namespace     string `json:"namespace"`
	Seq           string `json:"seq"`
	EnvelopeHash  string `json:"envelopeHash"`
	EnvelopeBytes int    `json:"envelopeBytes"`
}
type NativeEvidence struct {
	SourceSHA256 string `json:"sourceSha256"`
	MemoryLimit  string `json:"memoryLimit"`
	ChainHash    string `json:"chainHash"`
}
type Manifest struct {
	Version      int                `json:"version"`
	OperationID  string             `json:"operationId"`
	SpaceID      string             `json:"spaceId"`
	PageID       string             `json:"pageId"`
	Epoch        string             `json:"epoch"`
	StreamID     string             `json:"streamId"`
	Kind         string             `json:"kind"`
	Head         PublicationHead    `json:"membershipHead"`
	BaseRevision string             `json:"baseRevision"`
	Entries      []PublicationEntry `json:"entries"`
	PacketBytes  int                `json:"packetBytes"`
	PacketHash   string             `json:"packetHash"`
	Evidence     *NativeEvidence    `json:"nativeEvidence,omitzero"`
}
type SignedJob struct {
	Manifest  Manifest `json:"manifest"`
	Signature string   `json:"signature"`
}

func (m Manifest) signatureInput() ([]byte, error) {
	_, epoch := Decimal(m.Epoch, false)
	_, rev := Decimal(m.Head.Revision, false)
	base, prefix := strings.CutPrefix(m.BaseRevision, "v1:")
	packet, _ := Binary(m.PacketHash, 32)
	n := len(m.Entries)
	if m.Version != 1 || n < 1 || n > 200 || !ValidGeneratedID(m.OperationID) || !ValidSpaceID(m.SpaceID) || !ValidGeneratedID(m.PageID) || !ValidGeneratedID(m.StreamID) || !validNamespace(m.Kind) || !epoch || !rev || !ValidObjectID(m.Head.StatementHash) || !prefix || !ValidObjectID(base) || len(packet) != 32 {
		return nil, ErrInvalid
	}
	entries := binary.BigEndian.AppendUint32(nil, uint32(n))
	total := 0
	var last uint64
	for i, e := range m.Entries {
		seq, ok := Decimal(e.Seq, false)
		hash, _ := Binary(e.EnvelopeHash, 32)
		if !ok || i > 0 && seq != last+1 || e.Namespace != m.Kind || len(hash) != 32 || e.EnvelopeBytes < 1 || e.EnvelopeBytes > (256*1024+2048)*4/3+2048 {
			return nil, ErrInvalid
		}
		part, err := frame([]byte(e.Namespace), []byte(e.Seq), hash, []byte(strconv.Itoa(e.EnvelopeBytes)))
		if err != nil {
			return nil, err
		}
		entries = append(entries, part...)
		total += e.EnvelopeBytes
		last = seq
	}
	if total != m.PacketBytes || total > (4*1024*1024+n*2048)*4/3+n*2048 {
		return nil, ErrInvalid
	}
	evidence := []byte{0}
	if e := m.Evidence; e != nil {
		hash, _ := Binary(e.ChainHash, 32)
		if len(hash) != 32 || !ValidObjectID(e.SourceSHA256) || e.MemoryLimit != "512 MiB address-space limit" && e.MemoryLimit != "memory limit unavailable" {
			return nil, ErrInvalid
		}
		raw, err := frame([]byte(e.SourceSHA256), []byte(e.MemoryLimit), hash)
		if err != nil {
			return nil, err
		}
		evidence = append([]byte{1}, raw...)
	}
	return frame([]byte("tmt-colab-publication-v1"), []byte("1"), []byte(m.OperationID), []byte(m.SpaceID), []byte(m.PageID), []byte(m.Epoch), []byte(m.StreamID), []byte(m.Kind), []byte(m.Head.Revision), []byte(m.Head.StatementHash), []byte(m.BaseRevision), entries, []byte(strconv.Itoa(total)), packet, evidence)
}

func digestText(raw []byte) string {
	hash := sha256.Sum256(raw)
	return binaryEncoding.EncodeToString(hash[:])
}

func (m Manifest) Digest() (string, error) {
	raw, err := m.signatureInput()
	if err != nil {
		return "", err
	}
	return digestText(raw), nil
}

func ParseJob(raw []byte) (SignedJob, error) {
	var job SignedJob
	if len(raw) > 65536 || json.Unmarshal(raw, &job, json.RejectUnknownMembers(true)) != nil {
		return SignedJob{}, ErrInvalid
	}
	var fields struct {
		Manifest map[string]any `json:"manifest"`
	}
	if json.Unmarshal(raw, &fields) != nil {
		return SignedJob{}, ErrInvalid
	}
	if value, ok := fields.Manifest["nativeEvidence"]; ok && value == nil {
		return SignedJob{}, ErrInvalid
	}
	sig, _ := Binary(job.Signature, 64)
	if len(sig) != 64 {
		return SignedJob{}, ErrInvalid
	}
	_, err := job.Manifest.signatureInput()
	return job, err
}

// Verify authenticates the exact packet. The fold supplies the authorized writer.
func (j SignedJob) Verify(packet, key []byte) ([]*ObjectEnvelope, error) {
	m := j.Manifest
	raw, err := m.signatureInput()
	sig, _ := Binary(j.Signature, 64)
	if err != nil || len(packet) != m.PacketBytes || digestText(packet) != m.PacketHash || !VerifySignature(key, raw, sig) {
		return nil, ErrInvalid
	}
	var out []*ObjectEnvelope
	var previous [32]byte
	var size int
	for i, e := range m.Entries {
		obj, err := ParseObjectJSON(packet[:e.EnvelopeBytes])
		if err != nil {
			return nil, err
		}
		packet = packet[e.EnvelopeBytes:]
		h, err := obj.Header()
		c := h.Context
		if err != nil || c.Kind != "update" || c.Namespace != m.Kind || c.Space != m.SpaceID || c.Page != m.PageID || c.Epoch != m.Epoch || c.AuthorDevice != m.StreamID || c.MembershipRevision != m.Head.Revision || c.StreamSeq != e.Seq || i > 0 && c.PrevHash != previous {
			return nil, ErrInvalid
		}
		previous, err = obj.Hash()
		if err != nil || binaryEncoding.EncodeToString(previous[:]) != e.EnvelopeHash {
			return nil, ErrInvalid
		}
		input, err := obj.signatureInput()
		payload := len(obj.ciphertext) - objectTagSize
		size += payload
		if err != nil || payload > 256*1024 || size > 4*1024*1024 || !VerifySignature(key, input, obj.signature[:]) {
			return nil, ErrInvalid
		}
		out = append(out, obj)
	}
	return out, nil
}

// SignPublication derives all packet fields from the sealed updates.
func SignPublication(m Manifest, objects []*ObjectEnvelope, seed [32]byte) (SignedJob, []byte, error) {
	if len(objects) == 0 || len(objects) > 200 {
		return SignedJob{}, nil, ErrInvalid
	}
	m.Version = 1
	m.Entries = nil
	var packet []byte
	for _, obj := range objects {
		if obj == nil || len(obj.ciphertext) > 256*1024+objectTagSize {
			return SignedJob{}, nil, ErrInvalid
		}
		raw, err := obj.JSONV1()
		if err != nil {
			return SignedJob{}, nil, err
		}
		h, err := obj.Header()
		if err != nil {
			return SignedJob{}, nil, err
		}
		hash, err := obj.Hash()
		if err != nil {
			return SignedJob{}, nil, err
		}
		m.Entries = append(m.Entries, PublicationEntry{h.Context.Namespace, h.Context.StreamSeq, binaryEncoding.EncodeToString(hash[:]), len(raw)})
		packet = append(packet, raw...)
	}
	m.PacketBytes = len(packet)
	m.PacketHash = digestText(packet)
	input, err := m.signatureInput()
	if err != nil {
		return SignedJob{}, nil, err
	}
	key := ed25519.NewKeyFromSeed(seed[:])
	defer clear(key)
	j := SignedJob{m, binaryEncoding.EncodeToString(ed25519.Sign(key, input))}
	if _, err = j.Verify(packet, key[32:]); err != nil {
		return SignedJob{}, nil, err
	}
	return j, packet, nil
}
