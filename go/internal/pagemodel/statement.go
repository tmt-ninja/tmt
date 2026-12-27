package colabmodel

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	json "encoding/json/v2"
	"math"
	"strconv"
)

const statementDomain = "tmt-colab-membership-v1"

type StatementHeader struct {
	Space, Revision, Operation  string
	PreviousHash, PayloadDigest [32]byte
}

func (h StatementHeader) Encode() ([]byte, error) {
	rev, err := parseDecimal(h.Revision, false)
	if err != nil || !ValidSpaceID(h.Space) || !validStatementOperation(h.Operation) ||
		rev == 1 && h.PreviousHash != [32]byte{} {
		return nil, ErrInvalid
	}
	return frame([]byte(statementDomain), []byte("1"), []byte(h.Space), []byte(h.Revision),
		h.PreviousHash[:], []byte(h.Operation), h.PayloadDigest[:])
}

func DecodeStatementHeader(raw []byte) (StatementHeader, error) {
	f, err := splitFields(raw, 7, 1024)
	if err != nil || string(f[0]) != statementDomain || string(f[1]) != "1" ||
		len(f[4]) != 32 || len(f[6]) != 32 {
		return StatementHeader{}, ErrInvalid
	}
	h := StatementHeader{Space: string(f[2]), Revision: string(f[3]), Operation: string(f[5]),
		PreviousHash: [32]byte(f[4]), PayloadDigest: [32]byte(f[6])}
	if encoded, err := h.Encode(); err != nil || !bytes.Equal(encoded, raw) {
		return StatementHeader{}, ErrInvalid
	}
	return h, nil
}

type StatementEnvelope struct {
	statement, payload []byte
	signature          [64]byte
}

type statementWire struct {
	Statement string `json:"statement"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

type OwnerMember struct {
	ID                        string
	SigningKey, EncryptionKey [32]byte
}

type StatementHead struct {
	Revision    uint64
	Hash        [32]byte
	OwnerMember OwnerMember
}

type VerifiedStatement struct {
	Header  StatementHeader
	Payload any
	Head    StatementHead
}

func ParseStatementJSON(raw []byte) (*StatementEnvelope, error) {
	var w statementWire
	if len(raw) > (MaxStatementPayloadBytes+1024)*4/3+2048 ||
		json.Unmarshal(raw, &w, json.RejectUnknownMembers(true)) != nil {
		return nil, ErrInvalid
	}
	statement, hErr := decodeBinary(w.Statement, 1024)
	payload, pErr := decodeBinary(w.Payload, MaxStatementPayloadBytes)
	signature, sErr := decodeBinary(w.Signature, 64)
	if hErr != nil || pErr != nil || sErr != nil || len(signature) != 64 {
		return nil, ErrInvalid
	}
	h, err := DecodeStatementHeader(statement)
	if err != nil || sha256.Sum256(payload) != h.PayloadDigest {
		return nil, ErrInvalid
	}
	if _, err := DecodeStatementPayload(h.Operation, payload); err != nil {
		return nil, err
	}
	return &StatementEnvelope{statement, payload, [64]byte(signature)}, nil
}

func (e *StatementEnvelope) JSON() ([]byte, error) {
	return json.Marshal(statementWire{binaryEncoding.EncodeToString(e.statement),
		binaryEncoding.EncodeToString(e.payload), binaryEncoding.EncodeToString(e.signature[:])})
}

func (e *StatementEnvelope) Revision() (uint64, error) {
	h, err := DecodeStatementHeader(e.statement)
	if err != nil {
		return 0, err
	}
	return parseDecimal(h.Revision, false)
}

func (e *StatementEnvelope) Hash() ([32]byte, error) {
	input, err := frame([]byte("tmt-colab-membership-hash-v1"), e.statement, e.signature[:])
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(input), nil
}

// VerifyNext requires the caller's pinned space and highest retained head.
// Persisting the new head and applying the transition remain caller-owned.
func (e *StatementEnvelope) VerifyNext(space string, owner [32]byte, previous *StatementHead) (VerifiedStatement, error) {
	pinned, err := SpaceID(owner)
	if err != nil || pinned != space {
		return VerifiedStatement{}, ErrInvalid
	}
	h, err := DecodeStatementHeader(e.statement)
	if err != nil || h.Space != pinned || h.PayloadDigest != sha256.Sum256(e.payload) {
		return VerifiedStatement{}, ErrInvalid
	}
	revision, err := parseDecimal(h.Revision, false)
	if err != nil || !validNextStatement(revision, h.PreviousHash, previous) ||
		!VerifySignature(owner[:], e.statement, e.signature[:]) {
		return VerifiedStatement{}, ErrInvalid
	}
	payload, err := DecodeStatementPayload(h.Operation, e.payload)
	if err != nil || !validStatementScope(payload, h, owner) {
		return VerifiedStatement{}, ErrInvalid
	}
	member, err := statementOwnerBinding(payload, previous)
	if err != nil {
		return VerifiedStatement{}, err
	}
	hash, err := e.Hash()
	if err != nil {
		return VerifiedStatement{}, err
	}
	return VerifiedStatement{h, payload, StatementHead{revision, hash, member}}, nil
}

func validNextStatement(revision uint64, hash [32]byte, previous *StatementHead) bool {
	if previous == nil {
		return revision == 1 && hash == [32]byte{}
	}
	return previous.Revision < math.MaxUint64 && revision == previous.Revision+1 && hash == previous.Hash
}

func SignStatement(space string, previous *StatementHead, operation string, payload []byte, ownerSeed [32]byte) (*StatementEnvelope, error) {
	signer := ed25519.NewKeyFromSeed(ownerSeed[:])
	defer clear(signer)
	owner := [32]byte(signer[32:])
	if pinned, err := SpaceID(owner); err != nil || pinned != space {
		return nil, ErrInvalid
	}
	h := StatementHeader{Space: space, Revision: "1", Operation: operation, PayloadDigest: sha256.Sum256(payload)}
	if previous != nil {
		if previous.Revision == math.MaxUint64 {
			return nil, ErrInvalid
		}
		h.Revision, h.PreviousHash = strconv.FormatUint(previous.Revision+1, 10), previous.Hash
	}
	decoded, err := DecodeStatementPayload(operation, payload)
	if err != nil || !validStatementScope(decoded, h, owner) {
		return nil, ErrInvalid
	}
	if _, err := statementOwnerBinding(decoded, previous); err != nil {
		return nil, err
	}
	raw, err := h.Encode()
	if err != nil {
		return nil, err
	}
	return &StatementEnvelope{raw, bytes.Clone(payload), [64]byte(ed25519.Sign(signer, raw))}, nil
}

func validStatementScope(payload any, statement StatementHeader, owner [32]byte) bool {
	advance, ok := payload.(StatementEpochAdvance)
	if !ok {
		return true
	}
	if advance.Baseline.MembershipRevision != statement.Revision {
		return false
	}
	epoch, err := parseDecimal(advance.Epoch, false)
	if err != nil {
		return false
	}
	for _, cut := range advance.Cuts {
		e, err := parseDecimal(cut.Epoch, false)
		if err != nil || cut.PageID != advance.PageID || e >= epoch {
			return false
		}
	}
	for _, w := range advance.Wraps {
		h, err := w.Header()
		if err != nil || h.Space != statement.Space || h.SignerKey != owner || w.VerifyOwner(owner) != nil {
			return false
		}
	}
	return true
}

func statementOwnerBinding(payload any, previous *StatementHead) (OwnerMember, error) {
	if previous == nil {
		add, ok := payload.(StatementMemberAdd)
		if !ok || add.Role != "editor" {
			return OwnerMember{}, ErrInvalid
		}
		sign, sErr := payloadKey(add.SignKey)
		enc, eErr := payloadKey(add.EncKey)
		if sErr != nil || eErr != nil {
			return OwnerMember{}, ErrInvalid
		}
		return OwnerMember{add.MemberID, sign, enc}, nil
	}
	owner := previous.OwnerMember
	switch p := payload.(type) {
	case StatementMemberAdd:
		sign, sErr := payloadKey(p.SignKey)
		enc, eErr := payloadKey(p.EncKey)
		if sErr != nil || eErr != nil || p.MemberID == owner.ID ||
			sign == owner.SigningKey || enc == owner.EncryptionKey {
			return OwnerMember{}, ErrInvalid
		}
	case StatementMemberRemove:
		if p.MemberID == owner.ID {
			return OwnerMember{}, ErrInvalid
		}
	case StatementMemberRole:
		if p.MemberID == owner.ID {
			return OwnerMember{}, ErrInvalid
		}
	}
	return owner, nil
}

// TransitionDigest identifies the admitted local request independently of
// any fresh epoch secret, nonce or encrypted wrap produced by preparation.
func (e *StatementEnvelope) TransitionDigest(space, id string, expected uint64, page string) ([32]byte, error) {
	h, err := DecodeStatementHeader(e.statement)
	if err != nil || h.Space != space || h.Revision != strconv.FormatUint(expected+1, 10) {
		return [32]byte{}, ErrInvalid
	}
	return LocalTransitionDigest(space, id, expected, page, h.Operation, e.payload)
}

// LocalTransitionDigest binds a retry to the original owner revision and
// admitted statement payload before any new statement is signed.
func LocalTransitionDigest(space, id string, expected uint64, page, action string, payload []byte) ([32]byte, error) {
	if !ValidSpaceID(space) || !ValidGeneratedID(id) || !ValidGeneratedID(page) || expected == 0 {
		return [32]byte{}, ErrInvalid
	}
	var err error
	revision := strconv.AppendUint(nil, expected, 10)
	var input []byte
	if action == "epoch.advance" {
		input, err = frame([]byte("tmt-colab-local-epoch-request-v1"), []byte(space), []byte(id), revision, []byte(page))
	} else {
		input, err = frame([]byte("tmt-colab-local-transition-v1"), []byte(space), []byte(id), revision, []byte(action), payload)
	}
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(input), nil
}

// MatchesPolicy compares the CLI selection with the stored statement,
// leaving owner-derived epoch material inside the original envelope.
func (e *StatementEnvelope) MatchesPolicy(page, action, mode string) bool {
	h, err := DecodeStatementHeader(e.statement)
	if err != nil || h.Operation != action {
		return false
	}
	v, err := DecodeStatementPayload(action, e.payload)
	if err != nil {
		return false
	}
	switch p := v.(type) {
	case StatementPageShare:
		return p.PageID == page && p.Mode == mode
	case StatementPageHistory:
		return p.PageID == page && p.Mode == mode
	}
	return false
}
