package pagemodel

import (
	"encoding/json"
	"testing"
)

// The browser's Admission reads the same histories (admission.test.ts).
func TestArchiveHistoriesMatchCommittedVector(t *testing.T) {
	var v struct {
		Seed, Public, Space, Page string
		Chain                     json.RawMessage
		Cases                     []struct {
			Name                        string
			Log                         []json.RawMessage
			Admitted, Archived, Deleted *bool
			Writable                    []bool
		}
	}
	readVector(t, "unarchive-v1.json", &v)
	if len(v.Cases) == 0 {
		t.Fatal("no cases")
	}
	seed, owner := [32]byte(vectorHex(t, v.Seed)), [32]byte(vectorHex(t, v.Public))
	// The file does not name the owner member. The keyring derives it from the
	// owner seed, so this does too.
	member, err := ManagementMember(seed, v.Space)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := ParseCertificateChain(v.Chain)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if c.Name == "" || c.Admitted == nil || c.Archived == nil || c.Deleted == nil || len(c.Log) < 2 || len(c.Writable) != len(c.Log) {
				t.Fatalf("incomplete case: %+v", c)
			}
			log := make([][]byte, len(c.Log))
			for i, statement := range c.Log {
				log[i] = statement
			}
			fold := func(log [][]byte) (*Authority, error) {
				t.Helper()
				// Every statement is well signed, also in a refused history: only
				// the page's own rules can refuse it.
				verified, err := VerifyLog(v.Space, owner, member, log)
				if err != nil {
					t.Fatal("log:", err)
				}
				return verified.Fold(v.Page)
			}
			a, err := fold(log)
			if !*c.Admitted {
				if err == nil {
					t.Fatal("admitted a history that the file refuses")
				}
				if _, err := fold(log[:len(log)-1]); err != nil {
					t.Fatal("refused before the last statement:", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if a.Policy.Archived != *c.Archived || a.Policy.Deleted != *c.Deleted {
				t.Errorf("archived %t, deleted %t; want %t, %t", a.Policy.Archived, a.Policy.Deleted, *c.Archived, *c.Deleted)
			}
			for i, want := range c.Writable {
				// The file's device has the page's ID.
				if _, err := a.Writer(chain, v.Page, "own", uint64(i+1), nil); (err == nil) != want {
					t.Errorf("writer at revision %d: %v, want admitted %t", i+1, err, want)
				}
			}
		})
	}
}
