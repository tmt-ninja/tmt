package objects

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestLedgerFootprint(t *testing.T) {
	f := ledgerFixture(t)
	check(t, f.open())
	db := f.inner.db
	var before, pages, size int64
	check(t, db.QueryRow("SELECT COUNT(*) FROM intents").Scan(&before))
	tx, err := db.BeginTx(f.ctx, nil)
	check(t, err)
	defer tx.Rollback()
	const ext = "a-maximal-extension-name-32-chars"
	for i := range 4000 {
		key := func(fill byte) []byte {
			b := bytes.Repeat([]byte{fill}, 32)
			binary.BigEndian.PutUint64(b, uint64(i+1000))
			return b
		}
		_, err := tx.Exec("INSERT INTO namespaces VALUES (?,?,'open')", ext, key(1))
		check(t, err)
		_, err = tx.Exec("INSERT INTO intents VALUES (?,?,?,?,?,4096,?,1,2,'committed',1,4096,4096,1,0)", ext, key(2), key(1), key(3), key(4), bytes.Repeat([]byte{9}, 2048))
		check(t, err)
	}
	check(t, tx.Commit())
	check(t, db.QueryRow("PRAGMA page_count").Scan(&pages))
	check(t, db.QueryRow("PRAGMA page_size").Scan(&size))
	physical := pages * size
	if physical > 262144+(4000+before)*8192+4001*4608 || physical-65536 >= 4000*6144 {
		t.Fatalf("ledger occupies %d bytes", physical)
	}
}

func numbered(i, ns, n int) (Spec, []byte) {
	b := data(n, 7)
	s := spec(1, 2, 3, b)
	binary.BigEndian.PutUint16(s.Intent[:], uint16(i))
	binary.BigEndian.PutUint16(s.Key.Namespace[:], uint16(ns))
	binary.BigEndian.PutUint16(s.Key.Object[:], uint16(i))
	s.Binding = bytes.Repeat([]byte{9}, 2048)
	return s, b
}

func emptySize(t *testing.T) uint64 {
	f := setup(t)
	f.close()
	return metadata(t, f.db).Size
}

func (f *fixture) footprint(empty uint64) {
	t := f.t
	u, err := f.local.InstallationUsage(f.ctx)
	check(t, err)
	size := metadata(t, f.db).Size
	physical := size - min(size, empty)
	seen := map[[2]uint64]bool{}
	check(t, filepath.WalkDir(filepath.Dir(f.tree), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			entries, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			physical += 4096 + 128*uint64(len(entries))
		} else {
			m := metadata(t, path)
			key := [2]uint64{m.Device, m.Inode}
			if !seen[key] {
				seen[key] = true
				physical += (m.Size + 4095) / 4096 * 4096
			}
		}
		return nil
	}))
	if u.ChargedBytes < physical+262144 {
		t.Fatalf("footprint %d plus base exceeds %d", physical, u.ChargedBytes)
	}
}

func TestRetainedFootprint(t *testing.T) {
	empty := emptySize(t)
	for _, population := range []string{"tiny", "straddling", "dense", "pending", "tombstones", "unknown"} {
		t.Run(population, func(t *testing.T) {
			f := fresh(t)
			f.q.ActiveIntents = 1000
			check(t, f.open())
			switch population {
			case "tiny":
				for i := range 150 {
					f.upload(numbered(i+1, 1000+i, 1))
				}
			case "straddling":
				for i := range 90 {
					f.upload(numbered(i+1, 1000+i, []int{4096, 4097, 33000}[i%3]))
				}
			case "dense":
				for i := range 400 {
					f.upload(numbered(i+1, 1, i%2))
				}
			case "pending":
				for i := range 40 {
					s, b := numbered(i+1, 2000+i, 65541)
					_, err := f.Begin(f.ctx, s)
					check(t, err)
					_, err = f.Append(f.ctx, s.Intent, 0, b[:32768])
					check(t, err)
				}
			case "tombstones":
				var closing []Spec
				for i := range 60 {
					s, _ := numbered(i+1, 3000+i, 100)
					closing = append(closing, s)
					_, err := f.Begin(f.ctx, s)
					check(t, err)
				}
				for _, s := range closing[:30] {
					check(t, f.Discard(f.ctx, s.Intent))
				}
				f.now += 2 * 86400000
				for _, s := range closing[30:] {
					tr, err := f.Begin(f.ctx, s)
					check(t, err)
					want(t, tr.State, Expired)
				}
				for i := range 30 {
					s, b := numbered(i+100, 4000+i, 50)
					f.upload(s, b)
					check(t, f.RemoveNamespace(f.ctx, s.Key.Namespace))
				}
				want(t, f.usage().Entries, uint32(0))
			case "unknown":
				for i := range 40 {
					f.upload(numbered(i+1, 5000+i, 4097))
				}
				_, err := f.inner.db.Exec("UPDATE intents SET phase='unknown'")
				check(t, err)
			}
			f.footprint(empty)
		})
	}
}

// Measure from fixture metadata independently of production accounting.
func retained(t *testing.T, paths ...string) int64 {
	var total int64
	seen := map[[2]uint64]bool{}
	for _, path := range paths {
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			continue
		}
		check(t, err)
		m := metadata(t, path)
		key := [2]uint64{m.Device, m.Inode}
		if seen[key] {
			continue
		}
		seen[key] = true
		file, err := os.Open(path)
		check(t, err)
		_, blocks, err := sys.FileAllocation(file)
		check(t, err)
		check(t, file.Close())
		total += (max(info.Size(), blocks*512) + 4095) / 4096 * 4096
	}
	return total
}

func TestDistinctBodies(t *testing.T) {
	const mib = 1 << 20
	b := data(mib, 8)
	s := spec(1, 1, 1, b)
	empty := emptySize(t)
	for _, shape := range []string{"different", "larger", "sparse", "identical", "destination only", "linked", "stage only"} {
		t.Run(shape, func(t *testing.T) {
			f := fresh(t)
			if shape == "different" {
				f.q.ExtensionBytes = mib + 8192 + 4608 + 20480 + 8192 + 4096 + 4608
			}
			check(t, f.open())
			f.upload(s, b)
			f.close()
			f.damage("UPDATE intents SET phase='committing',staged=1")
			dest, stage := f.final(s), f.stage(s)
			expectedBody := b
			switch shape {
			case "linked":
				check(t, os.Link(dest, stage))
			case "stage only":
				check(t, os.Rename(dest, stage))
			case "destination only":
			default:
				check(t, os.WriteFile(stage, b, 0600))
				switch shape {
				case "different":
					expectedBody = bytes.Clone(b)
					expectedBody[17] ^= 255
					check(t, os.WriteFile(dest, expectedBody, 0600))
				case "larger":
					expectedBody = bytes.Repeat([]byte{7}, 3*mib)
					check(t, os.WriteFile(dest, expectedBody, 0600))
				case "sparse":
					check(t, os.WriteFile(dest+".sparse", nil, 0600))
					check(t, os.Truncate(dest+".sparse", 3*mib))
					check(t, os.Rename(dest+".sparse", dest))
					expectedBody = make([]byte, 3*mib)
				}
			}
			expected := max(int64(mib), retained(t, dest, stage))
			check(t, f.open())
			var phase string
			var charge int64
			check(t, f.inner.db.QueryRow("SELECT phase,payload_charged FROM intents").Scan(&phase, &charge))
			tr, err := f.Status(f.ctx, s.Intent)
			check(t, err)
			if !bytes.Equal(read(t, dest), expectedBody) {
				t.Fatal("destination overwritten")
			}
			f.footprint(empty)
			if shape == "linked" || shape == "stage only" {
				want(t, phase, "committed")
				want(t, charge, int64(mib))
				want(t, tr.State, Committed)
				absent(t, stage)
				want(t, links(t, dest), uint64(1))
				return
			}
			want(t, phase, "unknown")
			want(t, charge, expected)
			want(t, tr.State, Unknown)
			_, err = f.Commit(f.ctx, s.Intent)
			refusal(t, err, ErrUnavailable)
			if shape != "destination only" {
				if !bytes.Equal(read(t, stage), b) {
					t.Fatal("staging changed")
				}
				if charge < 2*mib {
					t.Fatal(charge)
				}
			}
			if (shape == "larger" || shape == "sparse") && charge < 4*mib {
				t.Fatal(charge)
			}
			if shape == "different" {
				tiny := spec(9, 9, 9, []byte("x"))
				_, err := f.Begin(f.ctx, tiny)
				refusal(t, err, Capacity("extension bytes"))
				beta, err := f.local.Handle("beta")
				check(t, err)
				_, err = beta.Begin(f.ctx, tiny)
				check(t, err)
			}
		})
	}
}
