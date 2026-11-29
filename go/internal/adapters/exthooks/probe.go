package exthooks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extcmd"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	deliveryMarker = "TMT_HOOK_DELIVERY"
	probeTimeout   = time.Second
	probeOutput    = 1024
)

// Probe negotiates capabilities with the resolved executable and returns its
// current consent evidence. The caller publishes that evidence separately.
func Probe(ctx context.Context, runner ports.Process, root home.Root, name, searchPath, coreExecutable string, now time.Time) (Consent, error) {
	path, err := extcmd.Resolve(name, searchPath)
	if err != nil {
		return Consent{}, unavailableConsent(err)
	}
	if path == "" {
		return Consent{}, &Fault{Code: "EXTENSION_NOT_FOUND", Message: fmt.Sprintf("No executable tmt-%s was found on PATH.", name)}
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return Consent{}, unavailableConsent(err)
	}
	fingerprint, err := verifiedFingerprint(path)
	if err != nil {
		var fault *Fault
		if errors.As(err, &fault) {
			return Consent{}, fault
		}
		return Consent{}, unavailableConsent(err)
	}
	digest, err := hashExecutable(path, fingerprint)
	if err != nil {
		return Consent{}, unavailableConsent(err)
	}
	spec, err := hookProcess(root, coreExecutable, path, "capabilities")
	if err != nil {
		return Consent{}, unavailableConsent(err)
	}
	spec.Timeout = probeTimeout
	spec.MaxOut = probeOutput
	observed, err := verifiedFingerprint(path)
	if err != nil || observed != fingerprint {
		return Consent{}, &Fault{Code: "EXTENSION_UNSAFE", Message: "The extension executable changed during verification."}
	}
	result, err := runner.Run(ctx, spec)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return Consent{}, &Fault{Code: "EXTENSION_HOOKS_UNAVAILABLE", Message: fmt.Sprintf(
			"The extension did not answer the hook capability probe in time. A newly installed executable can be slow to start the first time. If it misses again, the extension does not answer within the limit. Run again: %s extension hooks enable %s", flavor.Binary, name)}
	}
	if err != nil || result.ExitCode != 0 || result.Truncated || len(result.Stdout)+len(result.Stderr) > probeOutput {
		return Consent{}, incompatible("The extension did not answer the hook capability probe.")
	}
	capabilities := decodeCapabilities(result.Stdout)
	if capabilities == nil {
		return Consent{}, incompatible("The extension does not speak hook protocol 1.")
	}
	if !slices.Contains(capabilities, LifecycleCapability) && !slices.Contains(capabilities, ContextCapability) {
		return Consent{}, incompatible("The extension offers no hook capability this " + flavor.Binary + " supports.")
	}
	observed, err = verifiedFingerprint(path)
	if err != nil || observed != fingerprint {
		return Consent{}, &Fault{Code: "EXTENSION_UNSAFE", Message: "The extension executable changed during verification."}
	}
	return Consent{
		Name: name, Path: path, Digest: digest, Fingerprint: fingerprint, Protocol: ProtocolVersion,
		Capabilities: capabilities, ConsentedAtMs: uint64(max(0, now.UnixMilli())),
	}, nil
}

func incompatible(message string) error {
	return &Fault{Code: "EXTENSION_INCOMPATIBLE", Message: message}
}

func hookProcess(root home.Root, coreExecutable, path, operation string) (ports.ProcessSpec, error) {
	if !filepath.IsAbs(root.Dir) || !filepath.IsAbs(coreExecutable) || !filepath.IsAbs(path) {
		return ports.ProcessSpec{}, errors.New("extension hook invocation requires absolute home and executable paths")
	}
	env := invoke.OverlayEnv(home.CompanionEnv(os.Environ(), root), []string{
		"TMT_EXECUTABLE=" + coreExecutable, deliveryMarker + "=1",
	})
	return ports.ProcessSpec{Path: path, Args: []string{"__tmt-hooks", ProtocolVersion, operation}, Env: env}, nil
}

func hashExecutable(path string, expected sys.FileFingerprint) (string, error) {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer dir.Close()
	file, err := sys.OpenEntryNoFollow(dir, filepath.Base(path), os.O_RDONLY, 0)
	if err != nil {
		return "", err
	}
	defer file.Close()
	observed, err := sys.FingerprintFile(file)
	if err != nil || observed != expected {
		return "", errors.New("extension executable changed before hashing")
	}
	hash := sha256.New()
	if _, err := io.CopyN(hash, file, int64(expected.Size)); err != nil {
		return "", err
	}
	observed, err = sys.FingerprintFile(file)
	if err != nil || observed != expected {
		return "", errors.New("extension executable changed while hashing")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func decodeCapabilities(bytes []byte) []string {
	body, ok := strings.CutPrefix(string(bytes), "TMT-HOOKS/"+ProtocolVersion+"\n")
	if !ok {
		return nil
	}
	body, ok = strings.CutSuffix(body, "\n")
	if !ok {
		return nil
	}
	tokens := strings.Split(body, "\n")
	for _, token := range tokens {
		if len(token) == 0 || len(token) > 64 {
			return nil
		}
		for _, char := range token {
			if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '_' {
				return nil
			}
		}
	}
	slices.Sort(tokens)
	if len(slices.Compact(tokens)) != len(tokens) {
		return nil
	}
	return tokens
}
