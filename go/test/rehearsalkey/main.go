// Command rehearsalkey makes the throwaway key of a test-only rehearsal build
// (#8127). It writes a fresh 32-byte seed, base64url, to the named
// *.test-only-seed file (mode 0600, never overwritten) when the file is
// missing, and prints the matching public key, never the seed. build-cli.sh
// --rehearsal injects that public key into the test CLI; the test fixtures
// read the seed to sign the records of the archives they install. A rehearsal
// build is never shipped (go/internal/archtest).
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) != 2 || !strings.HasSuffix(os.Args[1], ".test-only-seed") {
		fmt.Fprintln(os.Stderr, "usage: rehearsalkey <path>.test-only-seed")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "rehearsalkey:", err)
		os.Exit(1)
	}
}

func run(path string) error {
	text, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		seed := make([]byte, ed25519.SeedSize)
		_, private, genErr := ed25519.GenerateKey(nil)
		if genErr != nil {
			return genErr
		}
		copy(seed, private.Seed())
		text = []byte(base64.RawURLEncoding.EncodeToString(seed) + "\n")
		file, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if openErr != nil {
			return openErr
		}
		if _, writeErr := file.Write(text); writeErr != nil {
			file.Close()
			return writeErr
		}
		if closeErr := file.Close(); closeErr != nil {
			return closeErr
		}
	} else if err != nil {
		return err
	}
	seed, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimSpace(string(text)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("the seed file is not a 32-byte base64url seed")
	}
	public := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	fmt.Println(base64.RawURLEncoding.EncodeToString(public))
	return nil
}
