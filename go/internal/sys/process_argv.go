//go:build darwin || linux

package sys

import (
	"bytes"
	"encoding/binary"
	"strings"
)

// ArgsStatus says why a process's argument vector was or was not read. Every
// failure fails closed: a caller never completes the read from another source
// (native tmt-sys ArgsError, #7366).
type ArgsStatus int

const (
	// ArgsRead means the vector was read.
	ArgsRead ArgsStatus = iota
	// ArgsGone is no such process, or a zombie whose arguments are gone.
	ArgsGone
	// ArgsDenied is another user's process: only a privileged reader (such as
	// setuid ps on macOS) may read it.
	ArgsDenied
	// ArgsUnreadable is a truncated, malformed or oversized answer, or an
	// unexpected error.
	ArgsUnreadable
)

// ArgsLimit is the most argument bytes read for one process.
const ArgsLimit = 1 << 20

// ProcessArgv reads one process's argument vector, argv[0] first, lossily
// decoded (macOS KERN_PROCARGS2, Linux /proc/<pid>/cmdline). It is what
// `ps -o args=` joins with spaces, and on macOS argv[0] is what `ps -o comm=`
// prints. The process can rewrite it: callers own incarnation checks around it.
func ProcessArgv(pid int) ([]string, ArgsStatus) {
	if pid <= 0 {
		return nil, ArgsGone
	}
	return readProcessArgv(pid)
}

// ProcessEnvironment reads the variables that keep accepts from the environment
// a process was started with. The rest, which can hold secrets, is dropped
// here. Callers own incarnation checks around it.
func ProcessEnvironment(pid int, keep func(name string) bool) (map[string]string, ArgsStatus) {
	if pid <= 0 {
		return nil, ArgsGone
	}
	raw, status := readProcessEnvironment(pid)
	if status != ArgsRead {
		return nil, status
	}
	return parseEnvironment(raw, keep)
}

// parseEnvironment reads NUL-terminated NAME=value entries. A system that
// withholds them answers none at all, which is unreadable, not empty.
func parseEnvironment(raw []byte, keep func(name string) bool) (map[string]string, ArgsStatus) {
	kept, found := map[string]string{}, false
	for entry := range bytes.SplitSeq(raw, []byte{0}) {
		name, value, ok := bytes.Cut(entry, []byte{'='})
		if !ok || len(name) == 0 {
			continue
		}
		found = true
		if _, seen := kept[string(name)]; !seen && keep(string(name)) {
			kept[string(name)] = string(value)
		}
	}
	if !found {
		return nil, ArgsUnreadable
	}
	return kept, ArgsRead
}

// parseProcargs2 reads the macOS KERN_PROCARGS2 layout: a native-endian argc,
// the exec path and its NUL, NUL padding, then argc NUL-terminated arguments
// (the environment after them is the rest it answers). Anything short of that, or an
// argc outside 1..4096, is unreadable: a truncated buffer is never a shorter
// argument vector.
func parseProcargs2(raw []byte) (argv []string, environment []byte, ok bool) {
	if len(raw) < 4 {
		return nil, nil, false
	}
	count := int32(binary.NativeEndian.Uint32(raw[:4]))
	if count < 1 || count > 4096 {
		return nil, nil, false
	}
	rest := raw[4:]
	end := bytes.IndexByte(rest, 0)
	if end < 0 {
		return nil, nil, false
	}
	rest = rest[end:]
	start := bytes.IndexFunc(rest, func(r rune) bool { return r != 0 })
	if start < 0 {
		return nil, nil, false
	}
	rest = rest[start:]
	argv = make([]string, 0, count)
	for range count {
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			return nil, nil, false
		}
		argv = append(argv, strings.ToValidUTF8(string(rest[:end]), "�"))
		rest = rest[end+1:]
	}
	if argv[0] == "" {
		return nil, nil, false
	}
	return argv, rest, true
}

// parseCmdline reads Linux /proc/<pid>/cmdline: NUL-terminated arguments.
// Empty (a kernel thread or a zombie), over the cap, or with an empty argv[0]
// is unreadable.
func parseCmdline(raw []byte) ([]string, bool) {
	if len(raw) == 0 || len(raw) > ArgsLimit {
		return nil, false
	}
	raw = bytes.TrimSuffix(raw, []byte{0})
	parts := bytes.Split(raw, []byte{0})
	argv := make([]string, 0, len(parts))
	for _, part := range parts {
		argv = append(argv, strings.ToValidUTF8(string(part), "�"))
	}
	if argv[0] == "" {
		return nil, false
	}
	return argv, true
}

// A setuid login parent keeps the caller's real UID, so signal 0 succeeds
// even though macOS withholds its arguments. Only a verified live link
// with that credential split can take the denied-name path here.
func procargs2Failure(state byte, realUID, effectiveUID, callerUID uint32) ArgsStatus {
	if state == 'Z' {
		return ArgsGone
	}
	if realUID == callerUID && effectiveUID == 0 && callerUID != 0 {
		return ArgsDenied
	}
	return ArgsUnreadable
}
