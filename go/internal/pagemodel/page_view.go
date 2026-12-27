package colabmodel

import (
	"crypto/rand"
	"strconv"
)

// PageViewContext names what a stored view is for. Name is its maker's name for
// the exact content and program.
type PageViewContext struct {
	Space, Page, Name string
	Epoch             uint64
}

const pageViewID = 32

// header is authenticated with the body and also derives its key, so a view
// opens only for the content it was sealed for.
func (c PageViewContext) header(id []byte) ([]byte, error) {
	return frame([]byte("tmt-colab-page-view-v1"), []byte(c.Space), []byte(c.Page), []byte(strconv.FormatUint(c.Epoch, 10)), []byte(c.Name), id)
}

// SealPageView encrypts this machine's own derived copy of a page under its
// epoch secret. It carries no signature: nobody else receives it.
func SealPageView(c PageViewContext, secret [32]byte, body []byte) ([]byte, error) {
	id := make([]byte, pageViewID)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	header, err := c.header(id)
	if err != nil {
		return nil, err
	}
	aead, err := objectCipher(secret, header)
	if err != nil {
		return nil, err
	}
	return aead.Seal(id, objectNonce[:], body, header), nil
}

func OpenPageView(c PageViewContext, secret [32]byte, sealed []byte) ([]byte, error) {
	if len(sealed) < pageViewID {
		return nil, ErrInvalid
	}
	header, err := c.header(sealed[:pageViewID])
	if err != nil {
		return nil, err
	}
	aead, err := objectCipher(secret, header)
	if err != nil {
		return nil, err
	}
	body, err := aead.Open(nil, objectNonce[:], sealed[pageViewID:], header)
	if err != nil {
		return nil, ErrInvalid
	}
	return body, nil
}
