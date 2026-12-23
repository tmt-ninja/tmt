package exthooks

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	consentName         = "extension-hooks.json"
	consentLimit        = 64 << 10
	ProtocolVersion     = "1"
	LifecycleCapability = "lifecycle_observations_v1"
	ContextCapability   = "context_v1"
)

type Consent struct {
	Name          string              `json:"name"`
	Path          string              `json:"path"`
	Digest        string              `json:"digest"`
	Fingerprint   sys.FileFingerprint `json:"fingerprint"`
	Protocol      string              `json:"protocol"`
	Capabilities  []string            `json:"capabilities"`
	ConsentedAtMs uint64              `json:"consentedAtMs"`
}

type Fault struct {
	Code    string
	Message string
}

func (f *Fault) Error() string { return f.Message }

func invalidConsent() error {
	return &Fault{Code: "EXTENSION_HOOKS_INVALID", Message: "The extension hook settings are not valid."}
}

func unavailableConsent(err error) error {
	return &Fault{Code: "EXTENSION_HOOKS_UNAVAILABLE", Message: fmt.Sprintf("Extension hook settings are unavailable: %v", err)}
}

// List reads the native consent record without creating state or invoking an extension.
func List(root home.Root) ([]Consent, error) {
	if !filepath.IsAbs(root.Dir) {
		return nil, unavailableConsent(errors.New("unresolved hook settings root"))
	}
	dir, err := os.Open(root.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []Consent{}, nil
	}
	if err != nil {
		return nil, unavailableConsent(err)
	}
	defer dir.Close()
	data, err := readConsentAt(dir, nil)
	if err != nil {
		return nil, err
	}
	return decodeConsents(data)
}

// Program is the consent as it stands, for the user's approval.
func (consent Consent) Program() userstate.Program {
	consent.ConsentedAtMs = 0
	entry, err := json.Marshal(consent)
	if err != nil {
		return userstate.Program{}
	}
	return userstate.NewProgram(userstate.Hooks, consent.Name, entry)
}

// approved lists the consents that may start their program.
func approved(root home.Root) ([]Consent, error) {
	consents, err := List(root)
	if err != nil || len(consents) == 0 {
		return nil, err
	}
	programs := userstate.ReadPrograms(root)
	return slices.DeleteFunc(consents, func(consent Consent) bool { return !programs.Approved(consent.Program()) }), nil
}

// Pending lists the consents that lack an approval. Changed ones name a
// program that is no longer the one the user enabled.
func Pending(root home.Root) (pending, changed []Consent, err error) {
	consents, err := List(root)
	if err != nil {
		return nil, nil, err
	}
	programs := userstate.ReadPrograms(root)
	for _, consent := range consents {
		switch {
		case programs.Approved(consent.Program()):
		case consent.intact():
			pending = append(pending, consent)
		default:
			changed = append(changed, consent)
		}
	}
	return pending, changed, nil
}

func (consent Consent) intact() bool {
	info, err := verifiedFingerprint(consent.Path)
	if err != nil || info != consent.Fingerprint {
		return false
	}
	digest, err := hashExecutable(consent.Path, info)
	return err == nil && digest == consent.Digest
}

// RecordOwn records the pending consents of TMT's own programs.
func RecordOwn(ctx context.Context, root home.Root, own func(Consent) bool) {
	pending, _, err := Pending(root)
	if err != nil {
		return
	}
	var programs []userstate.Program
	for _, consent := range pending {
		if own(consent) {
			programs = append(programs, consent.Program())
		}
	}
	if len(programs) != 0 {
		_ = userstate.ApprovePrograms(ctx, root, programs...) // tried again by the next command
	}
}

func readConsentAt(dir *os.File, validate func(*os.File) error) ([]byte, error) {
	file, err := sys.OpenEntryNoFollow(dir, consentName, os.O_RDONLY, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unavailableConsent(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, unavailableConsent(err)
	}
	if !info.Mode().IsRegular() || info.Size() > consentLimit {
		return nil, unavailableConsent(errors.New("invalid hook settings file type or size"))
	}
	if validate != nil {
		if err := validate(file); err != nil {
			return nil, unavailableConsent(err)
		}
	}
	body, err := io.ReadAll(io.LimitReader(file, consentLimit+1))
	if err != nil {
		return nil, unavailableConsent(err)
	}
	if len(body) > consentLimit {
		return nil, unavailableConsent(errors.New("hook settings exceed the size limit"))
	}
	return body, nil
}

func decodeConsents(body []byte) ([]Consent, error) {
	if body == nil {
		return []Consent{}, nil
	}
	var document struct {
		Version    *uint8            `json:"version"`
		Extensions *[]jsontext.Value `json:"extensions"`
	}
	if err := json.Unmarshal(body, &document, json.RejectUnknownMembers(true)); err != nil || document.Version == nil || document.Extensions == nil {
		return nil, invalidConsent()
	}
	if *document.Version != 1 {
		return nil, &Fault{Code: "EXTENSION_HOOKS_INVALID", Message: "The extension hook settings use an unsupported version."}
	}
	out := make([]Consent, 0, len(*document.Extensions))
	for _, raw := range *document.Extensions {
		var fields map[string]jsontext.Value
		var consent Consent
		if json.Unmarshal(raw, &fields) != nil || len(fields) != 7 ||
			json.Unmarshal(raw, &consent, json.RejectUnknownMembers(true)) != nil {
			return nil, invalidConsent()
		}
		for _, field := range fields {
			if field.Kind() == 'n' {
				return nil, invalidConsent()
			}
		}
		var fingerprint map[string]jsontext.Value
		if json.Unmarshal(fields["fingerprint"], &fingerprint) != nil || len(fingerprint) != 7 {
			return nil, invalidConsent()
		}
		for _, field := range fingerprint {
			if field.Kind() == 'n' {
				return nil, invalidConsent()
			}
		}
		out = append(out, consent)
	}
	return out, nil
}

func verifiedFingerprint(path string) (sys.FileFingerprint, error) {
	if !filepath.IsAbs(path) {
		return sys.FileFingerprint{}, &Fault{Code: "EXTENSION_UNSAFE", Message: "The extension executable path must be absolute."}
	}
	// Native executable_trust.rs verify_ownership (:45-66): the file first,
	// its directory last, so a file that is wrong in itself says so.
	info, err := sys.FingerprintPath(path)
	if err != nil {
		return sys.FileFingerprint{}, err
	}
	if info.Mode&0170000 != 0100000 || info.Mode&0111 == 0 {
		return sys.FileFingerprint{}, &Fault{Code: "EXTENSION_UNSAFE", Message: fmt.Sprintf("%s is not an executable file.", path)}
	}
	if info.UID != uint32(os.Getuid()) || info.Mode&022 != 0 {
		return sys.FileFingerprint{}, &Fault{Code: "EXTENSION_UNSAFE", Message: fmt.Sprintf("%s must be owned by you and not writable by others.", path)}
	}
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return sys.FileFingerprint{}, err
	}
	if !parent.IsDir() || parent.Mode().Perm()&022 != 0 {
		return sys.FileFingerprint{}, &Fault{Code: "EXTENSION_UNSAFE", Message: fmt.Sprintf("%s must not be writable by others.", filepath.Dir(path))}
	}
	return info, nil
}

// Verified admits one capability only while the approved executable is unchanged.
func (consent Consent) Verified(capability string) bool {
	if consent.Protocol != ProtocolVersion || !slices.Contains(consent.Capabilities, capability) {
		return false
	}
	info, err := verifiedFingerprint(consent.Path)
	return err == nil && info == consent.Fingerprint
}
