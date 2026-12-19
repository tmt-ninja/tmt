package core

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"regexp"
	"slices"
	"strings"
)

// Accept only literal foreground commands. Reject shell syntax we cannot
// classify without expansion, including quotes, substitutions and redirects.
const (
	ghArgs     = `(?:[ \t]+[a-zA-Z0-9_./:=,+-]+)*`
	statusRead = `gh[ \t]+(?:run[ \t]+(?:view|list)|pr[ \t]+(?:checks|view))` + ghArgs
	separator  = `[ \t]*[;\n]\s*`
	pause      = `sleep[ \t]+[0-9]+[smh]?`
)

var (
	directWatch = regexp.MustCompile(`^gh[ \t]+(run[ \t]+watch|pr[ \t]+checks)` + ghArgs + `$`)
	statusLoop  = regexp.MustCompile(`^while[ \t]+(true|:)` + separator + `do\s+` + statusRead + separator + `(` + pause + separator + `)?done$`)
	statusPair  = regexp.MustCompile(`^(` + statusRead + `)` + separator + pause + separator + `(` + statusRead + `)$`)
)

func pollingCommand(command string) bool {
	command = strings.TrimSpace(command)
	if !directWatch.MatchString(command) {
		if statusLoop.MatchString(command) {
			return true
		}
		pair := statusPair.FindStringSubmatch(command)
		if pair == nil {
			return false
		}
		// Compare two literal reads within this call only. Discard the key and
		// both fingerprints before returning the decision.
		var key [32]byte
		rand.Read(key[:])
		fingerprint := func(read string) []byte {
			mac := hmac.New(sha256.New, key[:])
			mac.Write([]byte(read))
			return mac.Sum(nil)
		}
		return hmac.Equal(fingerprint(pair[1]), fingerprint(pair[2]))
	}
	fields := strings.Fields(command)
	args := fields[3:]
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") || slices.Contains(args, "--") {
		return false
	}
	return fields[1] == "run" || slices.Contains(args, "--watch")
}
