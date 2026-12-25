package storage

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

// Pin the first 103 migrations from tmt-adapters/src/storage at 7bb31fbfa9
// separately from Go additions. NUL separates names, filenames and SQL.
func TestTrialSchemaPinsMatchNativeSources(t *testing.T) {
	const want = "bda3d1b48e3ee252a500165911b6a5f4e2d5fcaa5ca16374cb70c171bd85e9c9"
	if SchemaVersion != 119 || hookQueueVersion != 3 {
		t.Fatalf("incompatible schema: migrations %d, hook queue %d", SchemaVersion, hookQueueVersion)
	}
	digest := sha256.New()
	for _, name := range migrationNames[:103] {
		fmt.Fprintf(digest, "%s\x00", name)
	}
	files, err := Schema.ReadDir("schema")
	if err != nil {
		t.Fatal(err)
	}
	added := sha256.New()
	fmt.Fprintf(added, "%s\x00", migrationNames[103])
	for _, file := range files {
		data, err := Schema.ReadFile("schema/" + file.Name())
		if err != nil {
			t.Fatal(err)
		}
		if file.Name() == "105.sql" {
			const want105 = "51dd84439ad27a3eac4df845d74a8225c91ad77379240b9fe34cfc8286b4dcb1"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[104]+"\x00105.sql\x00"+string(data)+"\x00")))
			if got != want105 {
				t.Fatalf("migration 105 differs: %s", got)
			}
			continue
		}
		if file.Name() == "106.sql" {
			const want106 = "1bbc911d34a7ecb31468823727f4f4f62d5873ad72cd2fb2831ddfebbe833e54"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[105]+"\x00106.sql\x00"+string(data)+"\x00")))
			if got != want106 {
				t.Fatalf("migration 106 differs: %s", got)
			}
			continue
		}
		if file.Name() == "107.sql" {
			const want107 = "2409d8885c4938357c9df55b2c5256d484c8bcad84115c3281307f1906ebe6cc"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[106]+"\x00107.sql\x00"+string(data)+"\x00")))
			if got != want107 {
				t.Fatalf("migration 107 differs: %s", got)
			}
			continue
		}
		if file.Name() == "108.sql" {
			const want108 = "efebf4b0ef2894b425ebdac4971d88ae7d33f0673862485356420ec737c9be73"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[107]+"\x00108.sql\x00"+string(data)+"\x00")))
			if got != want108 {
				t.Fatalf("migration 108 differs: %s", got)
			}
			continue
		}
		if file.Name() == "109.sql" {
			const want109 = "608e9ee0c3c7439ad3db6d4ec6494e3159729513b32ea145b435275c2fe090a0"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[108]+"\x00109.sql\x00"+string(data)+"\x00")))
			if got != want109 {
				t.Fatalf("migration 109 differs: %s", got)
			}
			continue
		}
		if file.Name() == "110.sql" {
			const want110 = "23e556a9ce548760ff505f201ccfb44f78c5c764f3a44f18b55927b56967142e"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[109]+"\x00110.sql\x00"+string(data)+"\x00")))
			if got != want110 {
				t.Fatalf("migration 110 differs: %s", got)
			}
			continue
		}
		if file.Name() == "111.sql" {
			const want111 = "61a9754455659f57c7f1498f74603d77a01c4ea69c7e82e2ea78da2e4918cc30"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[110]+"\x00111.sql\x00"+string(data)+"\x00")))
			if got != want111 {
				t.Fatalf("migration 111 differs: %s", got)
			}
			continue
		}
		if file.Name() == "112.sql" {
			const want112 = "fb3311290578eaab84e2fd47e482d8cac6f7e7e8fa6824070bd31ce53037cbd0"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[111]+"\x00112.sql\x00"+string(data)+"\x00")))
			if got != want112 {
				t.Fatalf("migration 112 differs: %s", got)
			}
			continue
		}
		if file.Name() == "113.sql" {
			const want113 = "8c766d1a8f19e302e3cee240e71971f026bb136cad8411b4241920b0df11fc48"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[112]+"\x00113.sql\x00"+string(data)+"\x00")))
			if got != want113 {
				t.Fatalf("migration 113 differs: %s", got)
			}
			continue
		}
		if file.Name() == "114.sql" {
			const want114 = "39dd47c60d9bef9c90db7070d0c3c014119c386f2a426fe9d94f4544c387ea6b"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[113]+"\x00114.sql\x00"+string(data)+"\x00")))
			if got != want114 {
				t.Fatalf("migration 114 differs: %s", got)
			}
			continue
		}
		if file.Name() == "115.sql" {
			const want115 = "92dbece2d75725bd7fe173058059f58b9b51e421bb36d5b7b7f936b9cede42d0"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[114]+"\x00115.sql\x00"+string(data)+"\x00")))
			if got != want115 {
				t.Fatalf("migration 115 differs: %s", got)
			}
			continue
		}
		if file.Name() == "116.sql" {
			const want116 = "cc27ed0ddfb578ae11d263dcc65c67b24cd722e8bbaacac37febf98ad4baa397"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[115]+"\x00116.sql\x00"+string(data)+"\x00")))
			if got != want116 {
				t.Fatalf("migration 116 differs: %s", got)
			}
			continue
		}
		if file.Name() == "117.sql" {
			const want117 = "b1727c5255a1398b7b252f97262b80d99a6d777139a29893d61f9b643e5fa38d"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[116]+"\x00117.sql\x00"+string(data)+"\x00")))
			if got != want117 {
				t.Fatalf("migration 117 differs: %s", got)
			}
			continue
		}
		if file.Name() == "118.sql" {
			const want118 = "2476cfedb39da7f26350e00b0d011d823ad96face6b36eb9c2f930a6cc9363a0"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[117]+"\x00118.sql\x00"+string(data)+"\x00")))
			if got != want118 {
				t.Fatalf("migration 118 differs: %s", got)
			}
			continue
		}
		if file.Name() == "119.sql" {
			const want119 = "aea8b3365a51e7870489d8491683363f5b85dedbe319874c96992b1ba377250c"
			got := fmt.Sprintf("%x", sha256.Sum256([]byte(migrationNames[118]+"\x00119.sql\x00"+string(data)+"\x00")))
			if got != want119 {
				t.Fatalf("migration 119 differs: %s", got)
			}
			continue
		}
		target := digest
		if file.Name() == "104.sql" {
			target = added
		}
		fmt.Fprintf(target, "%s\x00%s\x00", file.Name(), data)
	}
	const wantGo = "af1a4de593f85b12ade46b7209f862a538ca3ff8aa4364bf4604990d95cb358c"
	if got := fmt.Sprintf("%x", added.Sum(nil)); got != wantGo {
		t.Fatalf("migration 104 differs: got %s, want %s", got, wantGo)
	}
	if got := fmt.Sprintf("%x", digest.Sum(nil)); got != want {
		t.Fatalf("migration names or SQL differ from the recorded Go migration history: got %s, want %s", got, want)
	}
}
