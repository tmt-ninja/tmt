package colabmodel

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestColabPublicKeyDerivationMatchesCommittedVectors(t *testing.T) {
	f, err := os.Open(filepath.Join(vectorsDir, "keys.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	var signing, encryption int
	for scanner.Scan() {
		var row struct{ Name, Kind, Seed, Public string }
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		t.Run(row.Name, func(t *testing.T) {
			seed := [32]byte(vectorHex(t, row.Seed))
			want := [32]byte(vectorHex(t, row.Public))
			switch row.Kind {
			case "ed25519":
				signing++
				if got := SigningPublicKey(seed); got != want {
					t.Fatalf("Ed25519 public key = %x; want %x", got, want)
				}
			case "x25519":
				encryption++
				got, err := EncryptionPublicKey(seed)
				if err != nil || got != want {
					t.Fatalf("X25519 public key = %x, %v; want %x", got, err, want)
				}
				seed[0] &= 248
				seed[31] = seed[31]&127 | 64
				if got, err := EncryptionPublicKey(seed); err != nil || got != want {
					t.Fatalf("clamped key differs: %v", err)
				}
			default:
				t.Fatalf("unknown key kind %q", row.Kind)
			}
		})
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if signing != 3 || encryption != 2 {
		t.Fatalf("signing rows %d and encryption rows %d; want 3 and 2", signing, encryption)
	}
}
