package colabdecoder

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

var savedDumps = []int{26, 60, 106, 147, 157, 192}

// hostileCorpus regenerates the archived #830 corpus: five fixed inputs and
// 256 xorshift mutations of valid.bin or of nothing, 261 in all.
func hostileCorpus(t *testing.T) [][]byte {
	t.Helper()
	valid, err := os.ReadFile("testdata/hostile/valid.bin")
	if err != nil {
		t.Fatal(err)
	}
	corpus := [][]byte{{}, bytes.Repeat([]byte{255}, 32), {1, 255, 255, 255, 255, 15}, {0, 255, 255, 255, 255, 15}, slices.Clone(valid)}
	seed := uint64(0x830c01ab)
	for n := range 256 {
		var input []byte
		if n%2 == 0 {
			input = slices.Clone(valid)
		}
		for range n%256 + 1 {
			seed ^= seed << 13
			seed ^= seed >> 7
			seed ^= seed << 17
			if n%2 == 0 {
				input[int(seed%uint64(len(input)))] ^= byte(seed >> 32)
			} else {
				input = append(input, byte(seed))
			}
		}
		if n%7 == 0 {
			input = input[:n%max(len(input), 1)]
		}
		corpus = append(corpus, input)
	}
	for _, index := range savedDumps {
		saved, err := os.ReadFile(filepath.Join("testdata/hostile", strconv.Itoa(index)+".bin"))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(corpus[index], saved) {
			t.Fatalf("generator drift at %d", index)
		}
	}
	return corpus
}

func contentFrame(updates ...[]byte) []byte {
	encoded := make([]string, len(updates))
	for i, update := range updates {
		encoded[i] = base64.RawURLEncoding.EncodeToString(update)
	}
	return []byte(`{"version":1,"namespace":"content","baseline":"","updates":["` +
		strings.Join(encoded, `","`) + `"]}`)
}

// TestArchivedHostileCorpusIsContainedTwice runs all 261 archived cases in
// fresh decoder children, twice: none returns result bytes, each ends with a
// diagnostic or at its one-second deadline with confirmed cleanup, every
// recorded child is reaped, and the owner decodes again after each saved dump.
func TestArchivedHostileCorpusIsContainedTwice(t *testing.T) {
	corpus := hostileCorpus(t)
	if len(corpus) != 261 {
		t.Fatalf("corpus has %d cases", len(corpus))
	}
	fixture := newChildFixture(t, "")
	descriptors := openDescriptors(t)
	for run := range 2 {
		start := time.Now()
		rejected, deadlines := 0, 0
		for index, input := range corpus {
			if time.Since(start) > 45*time.Second {
				t.Fatal("corpus run exceeded its budget")
			}
			fixture.forget(t)
			output, failure := runChild(fixture.program, contentFrame(input), time.Second)
			switch {
			case failure != nil:
				if failure.Kind != invoke.FailureDeadline || failure.Cleanup != invoke.CleanupConfirmed {
					t.Fatalf("case %d: %v, cleanup %d", index, failure, failure.Cleanup)
				}
				deadlines++
			case output.Status.Success() || len(output.Stdout) != 0:
				t.Fatalf("case %d returned a result: %+v %q", index, output.Status, output.Stdout)
			default:
				diagnostic := string(output.Stderr)
				if !strings.Contains(diagnostic, "decoder rejected") && !strings.Contains(diagnostic, "decoder panic") {
					t.Fatalf("case %d exited without a containment diagnostic: %q", index, diagnostic)
				}
				rejected++
			}
			if pid := fixture.recordedPID(t); pid != 0 {
				assertGone(t, pid)
			} else if failure == nil {
				t.Fatalf("case %d: no PID without a deadline", index)
			}
		}
		t.Logf("hostile run %d: 261 cases, %d rejected, %d deadlines; confirmed cleanup; %v", run, rejected, deadlines, time.Since(start))
	}
	owner, err := NewOwner(fixture.program)
	if err != nil {
		t.Fatal(err)
	}
	for _, index := range savedDumps {
		// As the native row: each dump under the production deadline, each
		// reuse under the test budget, so a loaded runner tests reuse only.
		if err := owner.SetDeadline(Deadline); err != nil {
			t.Fatal(err)
		}
		fixture.forget(t)
		_, err := owner.Decode(Batch{Namespace: "content", Updates: [][]byte{corpus[index]}}, nil)
		var failure *invoke.Error
		if !errors.Is(err, ErrRejected) && !(errors.As(err, &failure) && failure.Kind == invoke.FailureDeadline && failure.Cleanup == invoke.CleanupConfirmed) {
			t.Fatalf("saved dump %d was not contained: %v", index, err)
		}
		if pid := fixture.recordedPID(t); pid != 0 {
			assertGone(t, pid)
		}
		if err := owner.SetDeadline(time.Minute); err != nil {
			t.Fatal(err)
		}
		reply, err := owner.Decode(Batch{Namespace: "content"}, nil)
		if err != nil {
			t.Fatalf("owner not reusable after dump %d: %v", index, err)
		}
		assertGone(t, reply.ChildPID)
	}
	if after := openDescriptors(t); after != descriptors {
		t.Fatalf("descriptors leaked: %d before, %d after", descriptors, after)
	}
}

// TestArchivedValidSeedIsRefusedAtRowFour is gate 3: case 4 is valid.bin, a
// CRDT seed under the foreign `annotations` root. The native projection
// refuses it while its raw merge succeeds, and so does the Go child.
func TestArchivedValidSeedIsRefusedAtRowFour(t *testing.T) {
	corpus := hostileCorpus(t)
	request, err := readRequest(bytes.NewReader(contentFrame(corpus[4])))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := execute(request, false); !errors.Is(err, ErrRejected) {
		t.Fatalf("valid.bin projection = %v; want the native refusal", err)
	}
	request.MergeOnly = true
	if _, err := execute(request, false); err != nil {
		t.Fatalf("valid.bin raw merge = %v; want the native merge", err)
	}
	shape, err := scanState(corpus[4])
	if err != nil || len(shape.roots) != 1 || !has(map[string]any{"annotations": nil}, firstRoot(shape)) {
		t.Fatalf("valid.bin roots = %v, %v; want only annotations", shape.roots, err)
	}
}

func firstRoot(shape stateShape) string {
	for name := range shape.roots {
		return name
	}
	return ""
}
