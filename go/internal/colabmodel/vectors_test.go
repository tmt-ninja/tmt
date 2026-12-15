package colabmodel

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const vectorsDir = "../../../extensions/tmt-colab/contracts/vectors"

func readVector(t *testing.T, name string, value any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(vectorsDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, value); err != nil {
		t.Fatal(err)
	}
}

func vectorHex(t *testing.T, value string) []byte {
	t.Helper()
	raw, err := hex.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestColabStreamCutMatchesCommittedVector(t *testing.T) {
	var vector struct{ Cut string }
	readVector(t, "model-v1.json", &vector)
	want := vectorHex(t, vector.Cut)
	cut, err := DecodeStreamCut(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := cut.Encode()
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("cut = %x, %v; want %x", got, err, want)
	}
	if _, err := DecodeStreamCut(append(want, 0)); err == nil {
		t.Fatal("accepted trailing stream cut data")
	}
	if _, err := DecodeStreamCut(want[:len(want)-1]); err == nil {
		t.Fatal("accepted truncated stream cut")
	}
}

type fenceVector struct {
	Name, Space, Page, Epoch, Revision, HeadHash, Author, Fence string
}

func fenceVectors(t *testing.T) []fenceVector {
	t.Helper()
	var vector struct{ Cases []fenceVector }
	readVector(t, "attachment-fence-v1.json", &vector)
	if len(vector.Cases) < 7 {
		t.Fatalf("only %d attachment fence cases, want at least 7", len(vector.Cases))
	}
	return vector.Cases
}

func (c fenceVector) compute(t *testing.T) (string, error) {
	t.Helper()
	hash := vectorHex(t, c.HeadHash)
	if len(hash) != 32 {
		t.Fatal("bad head hash in fixture")
	}
	return MessageAttachmentFence(c.Space, c.Page, c.Epoch, c.Revision, [32]byte(hash), c.Author)
}

func TestColabMessageAttachmentFencesMatchCommittedVectors(t *testing.T) {
	for _, c := range fenceVectors(t) {
		t.Run(c.Name, func(t *testing.T) {
			got, err := c.compute(t)
			if err != nil || got != c.Fence {
				t.Fatalf("fence = %q, %v; want %q", got, err, c.Fence)
			}
		})
	}
}

func TestStreamCutBindsNamespaceAndRejectsImpossibleBoundaries(t *testing.T) {
	var vector struct{ Cut string }
	readVector(t, "model-v1.json", &vector)
	raw := vectorHex(t, vector.Cut)
	cut, err := DecodeStreamCut(raw)
	if err != nil {
		t.Fatal(err)
	}
	cut.Namespace = "own"
	if encoded, err := cut.Encode(); err != nil || bytes.Equal(encoded, raw) {
		t.Fatalf("owner namespace cut = %x, %v", encoded, err)
	}
	cut.Namespace = "invalid"
	if _, err := cut.Encode(); err == nil {
		t.Fatal("accepted unknown namespace")
	}
	cut.Namespace = "content"
	cut.CheckpointSeq = "4"
	if _, err := cut.Encode(); err == nil {
		t.Fatal("accepted checkpoint past tail")
	}
	cut.CheckpointSeq = "0"
	if _, err := cut.Encode(); err == nil {
		t.Fatal("accepted hash for absent checkpoint")
	}
	cut.CheckpointHash = nil
	cut.TailHeadSeq = "0"
	if _, err := cut.Encode(); err == nil {
		t.Fatal("accepted nonzero tail hash for empty stream")
	}
	cut.TailHeadHash = [32]byte{}
	if _, err := cut.Encode(); err != nil {
		t.Fatalf("empty stream rejected: %v", err)
	}
}

func TestMessageAttachmentFenceRejectsMalformedInputs(t *testing.T) {
	base := fenceVectors(t)[0]
	if got, err := base.compute(t); err != nil || got != base.Fence {
		t.Fatalf("baseline fence = %q, %v, want %q", got, err, base.Fence)
	}
	for name, mutate := range map[string]func(*fenceVector){
		"space":    func(c *fenceVector) { c.Space = "short" },
		"page":     func(c *fenceVector) { c.Page = "not-an-id" },
		"epoch":    func(c *fenceVector) { c.Epoch = "0" },
		"revision": func(c *fenceVector) { c.Revision = "01" },
		"author":   func(c *fenceVector) { c.Author = "x" },
	} {
		t.Run(name, func(t *testing.T) {
			c := base
			mutate(&c)
			if got, err := c.compute(t); err == nil || got != "" {
				t.Fatalf("invalid %s returned fence %q, %v", name, got, err)
			}
		})
	}
}
