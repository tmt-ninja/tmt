package colabmodel

import "strconv"

// DeviceProof is Remote's tmt-ext-cert-v1 binding of a Colab key to the
// authenticated door device. A proof for one purpose cannot certify the other.
type DeviceProof struct {
	PublicKey string `json:"publicKey"`
	IssuedAt  uint64 `json:"issuedAtMs"`
	Signature string `json:"signature"`
}

func (p DeviceProof) Verify(remote [32]byte, purpose string, now uint64) ([32]byte, error) {
	var key [32]byte
	raw, ok := Binary(p.PublicKey, 32)
	if !ok || len(raw) != 32 || p.IssuedAt > now || now > MaxTimestamp || now-p.IssuedAt > 600000 {
		return key, ErrInvalid
	}
	if purpose != "sign" && purpose != "enc" || purpose == "sign" && !ValidSigningKey(raw) || [32]byte(raw) == key {
		return key, ErrInvalid
	}
	sig, ok := Binary(p.Signature, 64)
	input, err := frame([]byte("tmt-ext-cert-v1"), []byte("colab"), []byte(purpose), raw, strconv.AppendUint(nil, p.IssuedAt, 10))
	if !ok || err != nil || !VerifySignature(remote[:], input, sig) {
		return key, ErrInvalid
	}
	return [32]byte(raw), nil
}
