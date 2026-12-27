package colabmodel

import "crypto/sha256"

// AttachmentNamespace is the page-scoped key used by upload, read and deletion.
func AttachmentNamespace(space, page string) ([32]byte, error) {
	if !ValidSpaceID(space) || !ValidGeneratedID(page) {
		return [32]byte{}, ErrInvalid
	}
	raw, err := frame([]byte("tmt-colab-attachment-namespace-v1"), []byte(space), []byte(page))
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}
