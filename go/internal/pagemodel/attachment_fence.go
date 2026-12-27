package colabmodel

import (
	"crypto/sha256"
	"encoding/hex"
)

// MessageAttachmentFence binds a message attachment to the membership head under
// which the caller admitted it. A concurrent foreign stream write does not affect it.
func MessageAttachmentFence(space, page, epoch, revision string, head [32]byte, author string) (string, error) {
	_, epochErr := parseDecimal(epoch, false)
	_, revisionErr := parseDecimal(revision, false)
	if !ValidSpaceID(space) || !ValidGeneratedID(page) || !ValidGeneratedID(author) ||
		epochErr != nil || revisionErr != nil {
		return "", ErrInvalid
	}
	input, err := frame([]byte("tmt-colab-attachment-fence-v1"), []byte("1"), []byte(space),
		[]byte(page), []byte(epoch), []byte(revision), head[:], []byte(author))
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(input)
	return "v1:" + hex.EncodeToString(digest[:]), nil
}
