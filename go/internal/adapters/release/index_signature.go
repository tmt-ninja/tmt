package release

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/edsig"
)

// indexDocumentKind separates signature domains, so a pointer signature can
// never authenticate a record and the reverse.
type indexDocumentKind string

const (
	indexPointer indexDocumentKind = "pointer"
	indexRecord  indexDocumentKind = "record"
)

// indexSignatureLimit bounds the <document>.sig sidecar.
const indexSignatureLimit = 1024

const indexSignatureSuffix = ".sig"

const indexSignatureDomain = "tmt-release-index-v1"

// Refusal codes carried as the reason of install, upgrade and extension
// failures when a release-index document cannot be authenticated.
const (
	CodeReleaseSignatureMissing = "RELEASE_SIGNATURE_MISSING"
	CodeReleaseSignatureInvalid = "RELEASE_SIGNATURE_INVALID"
	CodeReleaseKeyUntrusted     = "RELEASE_KEY_UNTRUSTED"
	CodeReleaseIndexRollback    = "RELEASE_INDEX_ROLLBACK"
	// CodeReleaseRecordMismatch refuses an offline archive or manifest that an
	// authentic signed record does not name (#8127).
	CodeReleaseRecordMismatch = "RELEASE_RECORD_MISMATCH"
)

// IndexRefusalCode returns the refusal code when err refuses a release-index
// document that could not be authenticated, for the failure envelope.
func IndexRefusalCode(err error) (string, bool) {
	var refusal *IndexAuthenticationError
	if errors.As(err, &refusal) {
		return refusal.Code, true
	}
	return "", false
}

// IndexAuthenticationError refuses a release-index document before any of
// its bytes are parsed or trusted.
type IndexAuthenticationError struct {
	Code    string
	Subject string
	detail  string
}

func (e *IndexAuthenticationError) Error() string {
	if e.Code == CodeReleaseRecordMismatch {
		return fmt.Sprintf("%s does not match its signed release record: %s. Use the archive and manifest of that release. Nothing was installed.%s", e.Subject, e.detail, buildLabel)
	}
	return fmt.Sprintf("The release index for %s could not be authenticated: %s. Nothing was installed.%s", e.Subject, e.detail, buildLabel)
}

type indexSignature struct {
	SchemaVersion uint64 `json:"schemaVersion"`
	KeyID         string `json:"keyId"`
	Signature     string `json:"signature"`
}

func indexSignedMessage(kind indexDocumentKind, document []byte) []byte {
	message := make([]byte, 0, len(indexSignatureDomain)+len(kind)+2+len(document))
	message = append(message, indexSignatureDomain...)
	message = append(message, 0)
	message = append(message, kind...)
	message = append(message, 0)
	return append(message, document...)
}

// verify authenticates the exact served document bytes against their
// sidecar. A nil sidecar means none could be read. Subject names the release
// in the refusal.
func (set indexKeySet) verify(kind indexDocumentKind, subject string, document, sidecar []byte) error {
	refuse := func(code, detail string) error {
		return &IndexAuthenticationError{Code: code, Subject: subject, detail: detail}
	}
	if sidecar == nil {
		return refuse(CodeReleaseSignatureMissing, "its signature is missing")
	}
	var sig indexSignature
	if len(sidecar) > indexSignatureLimit ||
		json.UnmarshalRead(bytes.NewReader(sidecar), &sig, json.RejectUnknownMembers(true)) != nil ||
		sig.SchemaVersion != 1 || !lowerHex(sig.KeyID, 16) {
		return refuse(CodeReleaseSignatureInvalid, "its signature is malformed")
	}
	public, trusted := set.lookup(sig.KeyID)
	if !trusted {
		return refuse(CodeReleaseKeyUntrusted, "it is signed by key "+sig.KeyID+", which this version of tmt does not trust")
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(sig.Signature)
	if err != nil || !edsig.Verify(public[:], indexSignedMessage(kind, document), raw) {
		return refuse(CodeReleaseSignatureInvalid, "its signature does not match")
	}
	return nil
}
