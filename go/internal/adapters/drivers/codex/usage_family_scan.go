//go:build darwin || linux

package codex

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	familyDayEntries      = 65_536
	familyClassifications = 64
	familyHeaderBytes     = 64 * 1024
	familyQuietMs         = 24 * 60 * 60 * 1000
	familyPendingGraceMs  = 60_000
)

type familyScanFiles struct {
	list     func(string) (*os.File, error)
	header   func(string) (*os.File, error)
	stat     func(string) (os.FileInfo, error)
	grew     func(string, core.UsageSourceCursor) bool
	tail     func(context.Context, string) (*usage.Source, error)
	baseline func(string) (core.UsageSourceCursor, bool)
	growth   func(string, core.UsageSourceCursor) (uint64, string)
}

func familyFiles(root *os.Root) familyScanFiles {
	return familyScanFiles{
		list:   func(name string) (*os.File, error) { return usage.OpenDir(root, name) },
		header: func(name string) (*os.File, error) { return usage.OpenTranscript(root, name) },
		stat:   root.Lstat,
		grew: func(name string, cursor core.UsageSourceCursor) bool {
			info, err := root.Lstat(name)
			if err != nil || !info.Mode().IsRegular() {
				return false
			}
			device, inode, ok := sys.FileDeviceInode(info)
			return ok && (device != cursor.Device || inode != cursor.Inode || uint64(info.Size()) != cursor.Offset)
		},
		tail: func(ctx context.Context, name string) (*usage.Source, error) {
			return usage.ReadSource(ctx, root, name)
		},
		baseline: func(name string) (core.UsageSourceCursor, bool) {
			file, err := usage.OpenTranscript(root, name)
			if err != nil {
				return core.UsageSourceCursor{}, false
			}
			defer file.Close()
			info, err := sys.FingerprintFile(file)
			return core.UsageSourceCursor{Device: info.Device, Inode: info.Inode}, err == nil
		},
		growth: func(name string, cursor core.UsageSourceCursor) (uint64, string) {
			file, err := usage.OpenTranscript(root, name)
			if err != nil {
				return 0, "child-unreadable"
			}
			defer file.Close()
			return familyMemberGrowth(file, cursor)
		},
	}
}

type familyCandidate struct {
	path, timestamp, filenameSession string
	modifiedMs                       uint64
}

type familyClassification struct {
	familyCandidate
	session, parent string
}

type familyDiscovery struct {
	classified     []familyClassification
	listingCeiling string
	unhandled      string
}

// scanFamily implements the listing and classification phases of native
// family.rs::discover. Only placement may authorize a later member tail read.
func scanFamily(ctx context.Context, files familyScanFiles, main, session, floor string,
	known map[string]bool, now uint64, warm bool, entryLimit int) (familyDiscovery, bool) {
	mainTime, mainSession := usage.FamilyRolloutPath(main)
	if mainSession == "" || mainSession != session {
		return familyDiscovery{}, false
	}
	from, ok := familyDateOf(floor)
	if !ok {
		floor = mainTime
		from, _ = familyDateOf(mainTime)
	}
	candidates, ceiling := listFamilyCandidates(ctx, files, from, main, floor, known, entryLimit)
	result := familyDiscovery{listingCeiling: ceiling}
	placed := 0
	for _, candidate := range candidates {
		if ctx.Err() != nil || placed == familyClassifications {
			result.unhandled = candidate.timestamp
			break
		}
		item := familyClassification{familyCandidate: candidate}
		age := now - min(now, candidate.modifiedMs)
		if !warm || age <= familyQuietMs {
			id, parent, pending := classifyFamilyHeader(files, candidate.path)
			if pending && age < familyPendingGraceMs {
				result.unhandled = candidate.timestamp
				break
			}
			item.session, item.parent = id, parent
			if id != "" {
				placed++
			}
		}
		result.classified = append(result.classified, item)
	}
	return result, true
}

type familyDate [3]uint64

func familyDateOf(timestamp string) (familyDate, bool) {
	if len(timestamp) < 10 {
		return familyDate{}, false
	}
	var date familyDate
	for i, field := range []string{timestamp[:4], timestamp[5:7], timestamp[8:10]} {
		value, err := strconv.ParseUint(strings.TrimPrefix(field, "+"), 10, 32)
		if err != nil {
			return familyDate{}, false
		}
		date[i] = value
	}
	return date, true
}

type familyDirectory struct {
	name   string
	number uint64
}

func familyDirectories(ctx context.Context, files familyScanFiles, path string) ([]familyDirectory, bool) {
	var directories []familyDirectory
	ok := visitFamilyDirectory(ctx, files, path, func(entry os.DirEntry) bool {
		if !entry.IsDir() {
			return true
		}
		if !utf8.ValidString(entry.Name()) {
			return false
		}
		if n, err := strconv.ParseUint(strings.TrimPrefix(entry.Name(), "+"), 10, 32); err == nil {
			directories = append(directories, familyDirectory{entry.Name(), n})
		}
		return true
	})
	slices.SortFunc(directories, func(a, b familyDirectory) int {
		return cmp.Or(cmp.Compare(a.number, b.number), cmp.Compare(a.name, b.name))
	})
	if !ok {
		return nil, false
	}
	return directories, true
}

func visitFamilyDirectory(ctx context.Context, files familyScanFiles, path string, visit func(os.DirEntry) bool) bool {
	if ctx.Err() != nil {
		return false
	}
	dir, err := files.list(path)
	if err != nil {
		return false
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(64)
		for _, entry := range entries {
			if ctx.Err() != nil || !visit(entry) {
				return false
			}
		}
		if err != nil {
			return err == io.EOF
		}
	}
}

func listFamilyDays(ctx context.Context, files familyScanFiles, from familyDate) ([]string, string) {
	var days []string
	var ceiling string
	years, ok := familyDirectories(ctx, files, ".")
	if !ok {
		return nil, familyFloor(from[0], 1)
	}
	for _, year := range years {
		if year.number < from[0] {
			continue
		}
		months, ok := familyDirectories(ctx, files, year.name)
		if !ok {
			ceiling = earliestFamilyTime(ceiling, familyFloor(year.number, 1))
			continue
		}
		for _, month := range months {
			if year.number == from[0] && month.number < from[1] {
				continue
			}
			path := filepath.Join(year.name, month.name)
			entries, ok := familyDirectories(ctx, files, path)
			if !ok {
				ceiling = earliestFamilyTime(ceiling, familyFloor(year.number, month.number))
				continue
			}
			for _, day := range entries {
				if year.number == from[0] && month.number == from[1] && day.number < from[2] {
					continue
				}
				days = append(days, filepath.Join(path, day.name))
			}
		}
	}
	return days, ceiling
}

func listFamilyCandidates(ctx context.Context, files familyScanFiles, from familyDate,
	main, floor string, known map[string]bool, remaining int) ([]familyCandidate, string) {
	days, ceiling := listFamilyDays(ctx, files, from)
	var candidates []familyCandidate
	for _, day := range days {
		ok := visitFamilyDirectory(ctx, files, day, func(entry os.DirEntry) bool {
			remaining--
			if remaining < 0 {
				return false
			}
			date, session := usage.FamilyRolloutName(entry.Name())
			if date == "" || date < floor {
				return true
			}
			path := filepath.Join(day, entry.Name())
			if path == main || known[path] {
				return true
			}
			var modifiedMs uint64
			if info, err := files.stat(path); err == nil {
				modifiedMs = uint64(max(int64(0), info.ModTime().UnixMilli()))
			}
			candidates = append(candidates, familyCandidate{path, date, session, modifiedMs})
			return true
		})
		if !ok {
			ceiling = earliestFamilyTime(ceiling, strings.ReplaceAll(day, "/", "-")+"T00-00-00")
			if remaining < 0 || ctx.Err() != nil {
				break
			}
		}
	}
	slices.SortStableFunc(candidates, func(a, b familyCandidate) int {
		return cmp.Or(cmp.Compare(a.timestamp, b.timestamp), cmp.Compare(a.filenameSession, b.filenameSession))
	})
	return candidates, ceiling
}

func earliestFamilyTime(current, stamp string) string {
	if current == "" || stamp < current {
		return stamp
	}
	return current
}

func familyFloor(year, month uint64) string {
	return fmt.Sprintf("%04d-%02d-01T00-00-00", year, month)
}

func classifyFamilyHeader(files familyScanFiles, path string) (session, parent string, pending bool) {
	file, err := files.header(path)
	if err != nil {
		return "", "", false
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 8192)
	var line []byte
	for {
		part, err := reader.ReadSlice('\n')
		if err == io.EOF {
			return "", "", len(line)+len(part) <= familyHeaderBytes
		}
		if err != nil && err != bufio.ErrBufferFull {
			return "", "", false
		}
		if err == nil {
			part = part[:len(part)-1]
		}
		if len(line)+len(part) > familyHeaderBytes {
			return "", "", false
		}
		line = append(line, part...)
		if err == nil {
			break
		}
	}
	var header struct {
		Type    string `json:"type"`
		Payload struct {
			ID     string `json:"id"`
			Parent string `json:"parent_thread_id"`
		} `json:"payload"`
	}
	// Unmarshal only the native discriminator and lineage fields. Decoder
	// errors can quote input, so keep them inside this function.
	if json.Unmarshal(line, &header) != nil || header.Type != "session_meta" || !usage.ValidFamilyUUID(header.Payload.ID) {
		return "", "", false
	}
	return header.Payload.ID, header.Payload.Parent, false
}
