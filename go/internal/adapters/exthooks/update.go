package exthooks

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const consentStage = "." + consentName + ".tmt-staging"

// Enable verifies and probes the requested extension before publishing consent.
func Enable(ctx context.Context, runner ports.Process, root home.Root, name, searchPath, coreExecutable string) (Consent, error) {
	consent, err := probe(ctx, runner, root, name, searchPath, coreExecutable)
	if err != nil {
		return Consent{}, err
	}
	consent.ConsentedAtMs = uint64(max(0, time.Now().UnixMilli()))
	_, err = updateConsent(ctx, root, name, &consent)
	return consent, err
}

// Disable withdraws consent by exact name and never invokes the extension.
func Disable(ctx context.Context, root home.Root, name string) (bool, error) {
	return updateConsent(ctx, root, name, nil)
}

func updateConsent(ctx context.Context, root home.Root, name string, enable *Consent) (bool, error) {
	if !filepath.IsAbs(root.Dir) {
		return false, unavailableConsent(errors.New("unresolved hook settings root"))
	}
	validate := privateConsent(filepath.Join(root.Dir, consentName), name, enable != nil)
	prior, err := readUpdateConsent(root.Dir, validate)
	if err != nil {
		return false, err
	}
	if prior == nil && enable == nil {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, unavailableConsent(err)
	}
	if enable != nil {
		if err := os.MkdirAll(root.Dir, 0700); err != nil {
			return false, unavailableConsent(err)
		}
	}
	operation := "disable"
	if enable != nil {
		operation = "enable"
	}
	document, err := extstate.New(root.Dir, filepath.Join(root.Dir, consentName), consentLimit,
		flavor.Binary+" extension hooks "+operation+" "+shellQuote(name))
	if err != nil {
		return false, unavailableConsent(err)
	}
	document.Admit = validate
	errUnchanged := errors.New("unchanged")
	err = document.Update(ctx, func(current []byte) ([]byte, error) {
		entries, err := decodeConsents(current)
		if err != nil {
			return nil, err
		}
		before := len(entries)
		entries = slices.DeleteFunc(entries, func(entry Consent) bool { return entry.Name == name })
		if enable != nil {
			observed, err := verifiedFingerprint(enable.Path)
			if err != nil || observed != enable.Fingerprint {
				return nil, &Fault{Code: "EXTENSION_UNSAFE", Message: "The extension executable changed during verification."}
			}
			if err := userstate.ApprovePrograms(ctx, root, enable.Program()); err != nil {
				return nil, unavailableConsent(err)
			}
			entries = append(entries, *enable)
			slices.SortFunc(entries, func(a, b Consent) int { return strings.Compare(a.Name, b.Name) })
		} else if len(entries) == before {
			return nil, errUnchanged
		} else if err := userstate.ForgetProgram(ctx, root, userstate.Hooks, name); err != nil {
			return nil, unavailableConsent(err)
		}
		next, err := json.Marshal(struct {
			Version    uint8     `json:"version"`
			Extensions []Consent `json:"extensions"`
		}{Version: 1, Extensions: entries}, jsontext.WithIndent("  "))
		if err != nil {
			return nil, unavailableConsent(err)
		}
		if len(next) > consentLimit {
			return nil, unavailableConsent(errors.New("updated hook settings exceed the size limit"))
		}
		if err := ctx.Err(); err != nil {
			return nil, unavailableConsent(err)
		}
		return next, nil
	})
	var state *extstate.Error
	switch {
	case errors.Is(err, errUnchanged):
		return false, nil
	case errors.As(err, &state):
		return false, unavailableConsent(err)
	case err != nil:
		var fault *Fault
		if errors.As(err, &fault) {
			return false, err
		}
		return false, unavailableConsent(err)
	}
	return true, nil
}

func readUpdateConsent(dir string, validate func(*os.File) error) ([]byte, error) {
	parent, err := os.Open(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, unavailableConsent(err)
	}
	defer parent.Close()
	data, err := readConsentAt(parent, validate)
	if err != nil || data == nil {
		return data, err
	}
	_, err = decodeConsents(data)
	return data, err
}

func privateConsent(path, name string, enable bool) func(*os.File) error {
	return func(file *os.File) error {
		info, err := sys.FingerprintFile(file)
		if err != nil {
			return err
		}
		if info.UID != uint32(os.Geteuid()) {
			return errors.New("hook settings must be an owned regular file")
		}
		if info.Mode&0777 == 0600 {
			return nil
		}
		operation := "disable"
		if enable {
			operation = "enable"
		}
		return fmt.Errorf("%s must have mode 0600; the change was not started. Fix: chmod 600 %s. Retry: %s extension hooks %s %s",
			path, shellQuote(path), flavor.Binary, operation, shellQuote(name))
	}
}

func shellQuote(text string) string { return "'" + strings.ReplaceAll(text, "'", "'\\''") + "'" }
