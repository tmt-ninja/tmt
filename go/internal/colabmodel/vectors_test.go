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

func TestColabMessageAttachmentFencesMatchCommittedVectors(t *testing.T) {
	var vector struct {
		Cases []struct {
			Name, Space, Page, Epoch, Revision, HeadHash, Author, Fence string
		}
	}
	readVector(t, "attachment-fence-v1.json", &vector)
	if len(vector.Cases) == 0 {
		t.Fatal("attachment fence corpus is empty")
	}
	for _, c := range vector.Cases {
		t.Run(c.Name, func(t *testing.T) {
			hash := vectorHex(t, c.HeadHash)
			if len(hash) != 32 {
				t.Fatal("bad head hash in fixture")
			}
			got, err := MessageAttachmentFence(c.Space, c.Page, c.Epoch, c.Revision, [32]byte(hash), c.Author)
			if err != nil || got != c.Fence {
				t.Fatalf("fence = %q, %v; want %q", got, err, c.Fence)
			}
		})
	}
}
