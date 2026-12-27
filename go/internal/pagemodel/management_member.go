package colabmodel

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
)

// ManagementCertificate binds a local device to the management member's
// original enrollment, without exporting the member's signing seed.
func ManagementCertificate(seed [32]byte, c Certificate, issuerHash [32]byte) (*CertificateChain, error) {
	member, err := ManagementMember(seed, c.Space)
	if err != nil || c.IssuerKind != "member" || c.IssuerID != member.ID {
		return nil, ErrInvalid
	}
	sign, err := deriveManagementSeed(seed, "tmt-colab-management-signing-seed-v1", c.Space)
	if err != nil {
		return nil, err
	}
	defer clear(sign[:])
	return IssueCertificate(c, issuerHash, sign)
}

func SealBaseline(seed, secret [32]byte, c ObjectContext, body []byte) (*ObjectEnvelope, error) {
	member, err := ManagementMember(seed, c.Space)
	if err != nil || c.Kind != "html" || c.AuthorDevice != member.ID {
		return nil, ErrInvalid
	}
	sign, err := deriveManagementSeed(seed, "tmt-colab-management-signing-seed-v1", c.Space)
	if err != nil {
		return nil, err
	}
	defer clear(sign[:])
	return SealObject(c, secret, sign, body)
}

func derivedID(ownerSeed [32]byte, label, space string) (string, error) {
	id, err := deriveManagementSeed(ownerSeed, label, space)
	if err != nil {
		return "", err
	}
	defer clear(id[:])
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	raw := hex.EncodeToString(id[:16])
	return raw[:8] + "-" + raw[8:12] + "-" + raw[12:16] + "-" + raw[16:20] + "-" + raw[20:], nil
}

// LocalWriter derives the CLI device, distinct from management and browser keys.
func LocalWriter(ownerSeed [32]byte, space string) (id string, sign, enc [32]byte, err error) {
	id, err = derivedID(ownerSeed, "tmt-colab-cli-device-id-v1", space)
	if err != nil {
		return
	}
	seed, err := deriveManagementSeed(ownerSeed, "tmt-colab-cli-encryption-seed-v1", space)
	if err != nil {
		return
	}
	defer clear(seed[:])
	enc, err = EncryptionPublicKey(seed)
	if err != nil {
		return
	}
	sign, err = deriveManagementSeed(ownerSeed, "tmt-colab-cli-signing-seed-v1", space)
	return
}

// GuestWriter derives the device that the hub signs a guest's comments with. Each
// member has their own, apart from the CLI device's. The guest never gets it.
func GuestWriter(ownerSeed [32]byte, space, member string) (id string, sign, enc [32]byte, err error) {
	if !ValidGeneratedID(member) {
		return "", sign, enc, ErrInvalid
	}
	if id, err = derivedID(ownerSeed, "tmt-colab-guest-device-id-v1:"+member, space); err != nil {
		return
	}
	seed, err := deriveManagementSeed(ownerSeed, "tmt-colab-guest-encryption-seed-v1:"+member, space)
	if err != nil {
		return
	}
	defer clear(seed[:])
	if enc, err = EncryptionPublicKey(seed); err != nil {
		return
	}
	sign, err = deriveManagementSeed(ownerSeed, "tmt-colab-guest-signing-seed-v1:"+member, space)
	return
}

// ManagementMember derives the owner-local principal from the keyring seed.
func ManagementMember(ownerSeed [32]byte, space string) (OwnerMember, error) {
	member, err := derivedID(ownerSeed, "tmt-colab-management-member-id-v1", space)
	if err != nil {
		return OwnerMember{}, err
	}
	sign, err := deriveManagementSeed(ownerSeed, "tmt-colab-management-signing-seed-v1", space)
	if err != nil {
		return OwnerMember{}, err
	}
	defer clear(sign[:])
	encrypt, err := deriveManagementSeed(ownerSeed, "tmt-colab-management-encryption-seed-v1", space)
	if err != nil {
		return OwnerMember{}, err
	}
	defer clear(encrypt[:])
	public, err := EncryptionPublicKey(encrypt)
	if err != nil {
		return OwnerMember{}, err
	}
	return OwnerMember{ID: member, SigningKey: SigningPublicKey(sign), EncryptionKey: public}, nil
}

func deriveManagementSeed(owner [32]byte, label, space string) ([32]byte, error) {
	info, err := frame([]byte(label), []byte(space))
	if err != nil {
		return [32]byte{}, err
	}
	seed, err := hkdf.Key(sha256.New, owner[:], nil, string(info), 32)
	if err != nil {
		return [32]byte{}, err
	}
	defer clear(seed)
	return [32]byte(seed), nil
}
