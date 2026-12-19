package release

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// Names of the signed release record and its sidecar, as the release publishes
// them. An archive install finds both in the archive's own directory (#8127).
const (
	LocalRecordName    = nativeRecordName
	LocalSidecarName   = nativeRecordName + indexSignatureSuffix
	legacySidecarHost  = "https://raw.githubusercontent.com/tmt-ninja/tmt/release-index/records/"
	localRecordRefusal = "Download both from the release that published this archive and put them next to it."
)

// AuthenticateLocalRelease proves that an archive and its manifest are the
// ones a signed release record names, before either is decoded. It reads
// tmt-release-record.json and tmt-release-record.json.sig from the archive's
// directory and requires a valid signature from a pinned key over the exact
// record bytes. There is no way to skip it. Product is "cli" or an extension
// name; version is the manifest's version.
func AuthenticateLocalRelease(product, version, target, archivePath string, manifest, archive []byte) error {
	return authenticateLocalRelease(pinnedIndexKeys, product, version, target, archivePath, manifest, archive)
}

func authenticateLocalRelease(keys indexKeySet, product, version, target, archivePath string, manifest, archive []byte) error {
	name := filepath.Base(archivePath)
	dir := filepath.Dir(archivePath)
	refuse := func(code, detail string) error {
		return &IndexAuthenticationError{Code: code, Subject: name, detail: detail}
	}
	missing := func(what string) error {
		tag := nativeProductTag(product, version)
		return refuse(CodeReleaseSignatureMissing, fmt.Sprintf(
			"its signed release record is missing: %s is not a readable file in %s. %s For a release published before signing, save %s%s.json.sig as %s",
			what, dir, localRecordRefusal, legacySidecarHost, tag, LocalSidecarName))
	}
	record, err := readLocalReleaseFile(filepath.Join(dir, LocalRecordName), nativeRecordLimit)
	if err != nil {
		return missing(LocalRecordName)
	}
	sidecar, err := readLocalReleaseFile(filepath.Join(dir, LocalSidecarName), indexSignatureLimit)
	if err != nil {
		return missing(LocalSidecarName)
	}
	if err := keys.verify(indexRecord, name, record, sidecar); err != nil {
		var refusal *IndexAuthenticationError
		if errors.As(err, &refusal) {
			refusal.detail += " (the record next to " + name + ")"
		}
		return err
	}
	mismatch := func(detail string) error {
		return refuse(CodeReleaseRecordMismatch, detail)
	}
	parsed, err := nativeVersionChannel(version)
	if err != nil {
		return mismatch("its manifest version is not a release version")
	}
	signed, err := parseNativeRecord(record, product, parsed, version)
	if err != nil {
		return mismatch("the signed record is for another release: " + err.Error())
	}
	if !localAssetMatches(signed.Manifest, manifest) {
		return mismatch("the manifest differs from the one the record names")
	}
	// The file may have been saved under another name; its bytes decide.
	asset, listed := signed.Archives[target]
	if !listed || !localAssetMatches(asset, archive) {
		return mismatch("the archive bytes differ from the ones the record names")
	}
	return nil
}

func localAssetMatches(asset nativeAsset, body []byte) bool {
	sum := sha256.Sum256(body)
	return asset.Size == len(body) && asset.SHA256 == hex.EncodeToString(sum[:])
}

func nativeVersionChannel(version string) (NativeChannel, error) {
	parsed, err := parseNativeVersion(version)
	if err != nil {
		return "", err
	}
	return parsed.channel(), nil
}

// readLocalReleaseFile reads one bounded regular file without following links.
func readLocalReleaseFile(path string, limit int64) ([]byte, error) {
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	body, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, errors.New("unreadable or too large")
	}
	if len(body) == 0 {
		return nil, errors.New("empty")
	}
	return body, nil
}
