package pagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const space, page, now = "space", "10000000-0000-4000-8000-000000000001", uint64(1_900_000_000_000)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func noEnv(string) string { return "" }

func keyFile(t testing.TB, root string) KeyFile {
	t.Helper()
	key, err := FindKeyFile(root, space, noEnv, "/nonexistent")
	must(t, err)
	return key
}

func newRoot(t testing.TB) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	return filepath.Join(dir, "data")
}

func openAt(t testing.TB, root string) *Store {
	t.Helper()
	if t.Name() != "TestASaveWaitsForTheDisk" {
		FastForTests = true
		defer func() { FastForTests = false }()
	}
	s, err := Open(t.Context(), root, space, keyFile(t, root))
	must(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

func block(s string) []byte {
	return fmt.Appendf(nil, `{"type":"paragraph","parent":"root","pos":"V","props":{},"text":{"s":%q,"marks":[]}}`, s)
}

func parts(texts ...string) map[string][]byte {
	out := map[string][]byte{"html": []byte(`""`), "meta": []byte(`{"title":"Secret title"}`)}
	for i, s := range texts {
		out[fmt.Sprint("block-", i)] = block(s)
	}
	return out
}

func load(t testing.TB, s *Store, id string) *Page {
	t.Helper()
	p, err := s.Load(t.Context(), id)
	must(t, err)
	return p
}

// store saves one step that nobody in particular made.
func store(t testing.TB, s *Store, p *Page, at uint64, step Step) {
	t.Helper()
	step.Change.Revision, step.Change.At = p.Revision+1, at
	must(t, s.Save(t.Context(), p, []*Step{&step}))
}

func trash(root string, until uint64, text string) *Trashed {
	return &Trashed{HiddenBlock: colabschema.HiddenBlock{Root: root, Until: until}, Value: block(text)}
}

// files are the store's files as they lie on the disk.
func files(t testing.TB, root string) []byte {
	t.Helper()
	var all []byte
	names, err := filepath.Glob(filepath.Join(root, "colab", "pages.db*"))
	must(t, err)
	for _, name := range names {
		raw, err := os.ReadFile(name)
		must(t, err)
		all = append(all, raw...)
	}
	return all
}

func pragma(t testing.TB, s *Store, name string) (value string) {
	t.Helper()
	must(t, s.db.QueryRowContext(t.Context(), "PRAGMA "+name).Scan(&value))
	return value
}

func TestASaveWaitsForTheDisk(t *testing.T) {
	s := openAt(t, newRoot(t))
	for name, want := range map[string]string{"journal_mode": "wal", "synchronous": "2", "fullfsync": "1", "checkpoint_fullfsync": "1", "secure_delete": "1"} {
		if got := pragma(t, s, name); got != want {
			t.Errorf("%s is %s, want %s", name, got, want)
		}
	}
}

func TestNothingReadableIsStored(t *testing.T) {
	root := newRoot(t)
	s := openAt(t, root)
	must(t, s.Create(t.Context(), page, now, parts("Visible words"), map[string]*Trashed{"gone": trash("gone", now+KeptFor, "Deleted words")}))
	p := load(t, s, page)
	store(t, s, p, now, Step{Change: Change{Value: []byte(`{"ops":"Changed words"}`)}, Versions: []Version{{ID: "block-0", Value: block("Earlier words"), Who: Who{Name: "Somebody"}}}})
	raw := files(t, root)
	for _, word := range []string{"words", "Somebody", "Visible", "Deleted", "Changed", "Earlier", "Secret", "title", "paragraph"} {
		if bytes.Contains(raw, []byte(word)) {
			t.Errorf("%q is readable in the files", word)
		}
	}
	key, err := os.ReadFile(s.KeyPath())
	must(t, err)
	if bytes.Contains(raw, key) {
		t.Error("the files hold the key")
	}
	if p = load(t, s, page); !strings.Contains(string(p.Parts["block-0"]), "Visible words") || len(p.Changes) != 1 || p.Left.Blocks != 1 {
		t.Fatalf("%+v", p)
	}
}

// A copied file does not let anyone try out which short change was made.
func TestAChangesHashNeedsThePagesKey(t *testing.T) {
	s := openAt(t, newRoot(t))
	change := []byte(`{"number":1}`)
	plain := sha256.Sum256(change)
	seen := map[string]bool{string(plain[:]): true}
	for _, id := range []string{page, "10000000-0000-4000-8000-000000000002"} {
		must(t, s.Create(t.Context(), id, now, parts("One"), nil))
		p := load(t, s, id)
		hash := string(p.Hash(change))
		if seen[hash] || hash != string(load(t, s, id).Hash(change)) {
			t.Fatal("the hash is the same without the page's key, or changes")
		}
		seen[hash] = true
	}
}

// Every value that the program relies on beside a sealed row is bound into it.
func TestARowOpensOnlyInItsPlace(t *testing.T) {
	const other = "10000000-0000-4000-8000-000000000002"
	for name, change := range map[string]string{
		"a part of another block":    "UPDATE parts SET value=(SELECT value FROM parts WHERE id='block-1' AND page='" + page + "') WHERE id='block-0'",
		"a part of another page":     "UPDATE parts SET value=(SELECT value FROM parts WHERE id='block-0' AND page='" + other + "') WHERE id='block-0' AND page='" + page + "'",
		"a part's revision":          "UPDATE parts SET revision=revision+1",
		"the key of another page":    "UPDATE pages SET key=(SELECT key FROM pages WHERE page='" + other + "') WHERE page='" + page + "'",
		"a change's time":            "UPDATE changes SET at=at+1",
		"a later end in the trash":   "UPDATE trash SET until=until+1",
		"no end in the trash":        "UPDATE trash SET until=NULL",
		"another root in the trash":  "UPDATE trash SET root='block-0'",
		"a version's time":           "UPDATE versions SET at=at+1",
		"a version of another block": "UPDATE versions SET id='block-1'",
		"another name in the trash":  "UPDATE trash SET who=(SELECT who FROM versions)",
		"the name of a version":      "UPDATE versions SET who=(SELECT who FROM trash)",
		"a trash row on the page":    "UPDATE parts SET value=(SELECT value FROM trash) WHERE id='block-0'",
	} {
		t.Run(name, func(t *testing.T) {
			s := openAt(t, newRoot(t))
			for _, id := range []string{page, other} {
				must(t, s.Create(t.Context(), id, now, parts("One", "Two"), nil))
			}
			store(t, s, load(t, s, page), now, Step{Change: Change{Value: []byte(`{}`)}, Trash: map[string]*Trashed{"gone": {HiddenBlock: colabschema.HiddenBlock{Root: "gone", Until: now + 10}, Value: block("Gone"), Who: Who{Name: "One"}}}, Versions: []Version{{ID: "block-0", Value: block("Old"), Who: Who{Name: "Two"}}}})
			everything := func() error {
				p, err := s.Load(t.Context(), page)
				if err != nil {
					return err
				}
				_, err = s.Trash(t.Context(), p, now)
				_, err0 := s.Versions(t.Context(), p, "block-0", now)
				_, err1 := s.Versions(t.Context(), p, "block-1", now)
				return errors.Join(err, err0, err1)
			}
			must(t, everything())
			result, err := s.db.ExecContext(t.Context(), change)
			must(t, err)
			if n, _ := result.RowsAffected(); n == 0 {
				t.Fatal("nothing was changed")
			}
			if err = everything(); !errors.Is(err, ErrSealed) {
				t.Fatal("the row was taken", err)
			}
		})
	}
}

// Removed rows are gone from every file of the store: their text, and also
// the sealed bytes that a key found later would open.
func TestRemovedRowsLeaveNoBytes(t *testing.T) {
	root := newRoot(t)
	s := openAt(t, root)
	gone := map[string]*Trashed{}
	for n := range 300 {
		gone[fmt.Sprint("gone-", n)] = trash(fmt.Sprint("gone-", n), now+uint64(n%2), strings.Repeat("Deleted words ", 1+n%90))
	}
	gone["asked"] = trash("asked", 0, "Asked for")
	must(t, s.Create(t.Context(), page, now-KeptFor, parts("Visible words"), gone))
	p := load(t, s, page)
	for n := range 60 {
		store(t, s, p, now-KeptFor+uint64(n%2), Step{Change: Change{Value: block("Changed words")}, Versions: []Version{{ID: "block-0", Value: block(strings.Repeat("Earlier words ", 1+n))}}})
	}
	sealed := map[string][][]byte{}
	for table, old := range map[string]string{"trash": "until<?", "versions": "at<?", "changes": "at<?"} {
		than := int64(now + 1)
		if table != "trash" {
			than = int64(now + 1 - KeptFor)
		}
		rows, err := s.db.QueryContext(t.Context(), "SELECT value FROM "+table+" WHERE "+old, than)
		must(t, err)
		for rows.Next() {
			var value []byte
			must(t, rows.Scan(&value))
			sealed[table] = append(sealed[table], value)
		}
		must(t, errors.Join(rows.Err(), rows.Close()))
		if len(sealed[table]) < 30 {
			t.Fatal("too few rows end", table, len(sealed[table]))
		}
	}
	// Any 24 bytes in the middle of a sealed value stand for it.
	left := func(table string) (n int) {
		raw := files(t, root)
		for _, value := range sealed[table] {
			for at := 12; at+24 <= len(value); at += 24 {
				if bytes.Contains(raw, value[at:at+24]) {
					n++
					break
				}
			}
		}
		return n
	}
	for table := range sealed {
		if left(table) == 0 {
			t.Fatal("the search does not find rows that are there", table)
		}
	}
	must(t, s.Expire(t.Context(), now+1))
	for table, rows := range sealed {
		if n := left(table); n > 0 {
			t.Errorf("%d of %d removed rows of %s are still in the files", n, len(rows), table)
		}
	}
	if bytes.Contains(files(t, root), []byte("words")) {
		t.Error("there is readable text")
	}
	if info, err := os.Stat(filepath.Join(root, "colab", "pages.db-wal")); err != nil || info.Size() > 10<<10 {
		t.Error("the log was not emptied", info, err)
	}
	have, err := s.Trash(t.Context(), p, now+1)
	must(t, err)
	if len(have) != 151 || have["asked"] == nil || have["gone-0"] != nil || have["gone-1"] == nil {
		t.Fatal("wrong rows are left", len(have))
	}
	// With the page go its key and all its rows.
	var key []byte
	must(t, s.db.QueryRowContext(t.Context(), "SELECT key FROM pages").Scan(&key))
	must(t, s.Delete(t.Context(), page))
	if bytes.Contains(files(t, root), key[12:36]) {
		t.Error("the key of a deleted page is still in the files")
	}
	for _, table := range tables {
		var n int
		must(t, s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM "+table).Scan(&n))
		if n > 0 {
			t.Errorf("%d rows of a deleted page are in %s", n, table)
		}
	}
	if info, err := os.Stat(filepath.Join(root, "colab", "pages.db")); err != nil || info.Size() > 100<<10 {
		t.Error("the file keeps its free space", info.Size(), err)
	}
}

// What is past its time cannot come back, also before its row is removed.
func TestNothingComesBackAfterItsTime(t *testing.T) {
	s := openAt(t, newRoot(t))
	must(t, s.Create(t.Context(), page, now, parts("One"), map[string]*Trashed{"gone": trash("gone", now+KeptFor, "Gone")}))
	p := load(t, s, page)
	store(t, s, p, now, Step{Versions: []Version{{ID: "block-0", Value: block("Old")}}})
	for at, want := range map[uint64]int{now + KeptFor: 1, now + KeptFor + 1: 0} {
		rows, err := s.Trash(t.Context(), p, at)
		must(t, err)
		versions, err := s.Versions(t.Context(), p, "block-0", at)
		must(t, err)
		if len(rows) != want || len(versions) != want {
			t.Errorf("at %d: %d deleted blocks and %d versions, want %d", at-now, len(rows), len(versions), want)
		}
	}
}

func TestTypingKeepsOneVersionForAWhile(t *testing.T) {
	s := openAt(t, newRoot(t))
	must(t, s.Create(t.Context(), page, now, parts("One"), nil))
	p := load(t, s, page)
	for n, v := range []struct {
		at     uint64
		person string
		kept   bool
	}{{0, "a", true}, {1, "a", false}, {2, "b", true}, {3, "", true}, {4, "", true}, {TypingVersion - 1, "a", false}, {TypingVersion, "a", true}, {TypingVersion + 1, "a", false}} {
		before, err := s.Versions(t.Context(), p, "block-0", now)
		must(t, err)
		store(t, s, p, now+v.at, Step{Versions: []Version{{ID: "block-0", Person: v.person, Value: block("Old")}}})
		after, err := s.Versions(t.Context(), p, "block-0", now)
		must(t, err)
		if (len(after) > len(before)) != v.kept {
			t.Errorf("edit %d: kept %v, want %v", n, !v.kept, v.kept)
		}
	}
}

// The oldest versions go when there are too many. Deleted blocks never do.
func TestVersionsHaveALimit(t *testing.T) {
	s := openAt(t, newRoot(t))
	must(t, s.Create(t.Context(), page, now, parts("One"), map[string]*Trashed{"gone": trash("gone", now+KeptFor, strings.Repeat("g", 1<<20))}))
	p := load(t, s, page)
	big := block(strings.Repeat("v", 1<<20))
	for range 10 {
		store(t, s, p, now, Step{Versions: []Version{{ID: "block-0", Value: big}}})
	}
	versions, err := s.Versions(t.Context(), p, "block-0", now)
	must(t, err)
	if len(versions) != 7 || versions[0].Revision != 11 {
		t.Fatal(len(versions), versions[0].Revision)
	}
	if rows, err := s.Trash(t.Context(), p, now); err != nil || len(rows) != 1 {
		t.Fatal("a deleted block went for the versions", err)
	}
}

func reason(err error) string {
	var failure *KeyError
	if errors.As(err, &failure) {
		return failure.Reason
	}
	return fmt.Sprint(err)
}

func TestAMissingOrWrongKeyIsRefusedAndNeverReplaced(t *testing.T) {
	for name, c := range map[string]struct {
		change func(path string) error
		want   string
	}{
		"missing":   {os.Remove, "is missing"},
		"wrong":     {func(p string) error { return os.WriteFile(p, bytes.Repeat([]byte{7}, 32), 0o600) }, "belongs to another store"},
		"short":     {func(p string) error { return os.WriteFile(p, []byte("short"), 0o600) }, "does not hold 32 bytes"},
		"long":      {func(p string) error { return os.WriteFile(p, bytes.Repeat([]byte{7}, 33), 0o600) }, "does not hold 32 bytes"},
		"readable":  {func(p string) error { return os.Chmod(p, 0o640) }, "must be a regular file of yours with mode 0600"},
		"in a link": {func(p string) error { return errors.Join(os.Rename(p, p+".real"), os.Symlink(p+".real", p)) }, "too many levels of symbolic links"},
		"in an open folder": {func(p string) error { return os.Chmod(filepath.Dir(p), 0o755) },
			"is in a folder that other users can open; it must be yours with mode 0700"},
	} {
		t.Run(name, func(t *testing.T) {
			root := newRoot(t)
			s := openAt(t, root)
			must(t, s.Create(t.Context(), page, now, parts("One"), nil))
			must(t, s.Close())
			file := keyFile(t, root)
			must(t, c.change(file.Path))
			before, _ := os.ReadFile(file.Path)
			_, err := Open(t.Context(), root, space, file)
			if !strings.Contains(reason(err), c.want) {
				t.Fatal(err)
			}
			after, _ := os.ReadFile(file.Path)
			if !bytes.Equal(before, after) {
				t.Fatal("the key file was changed")
			}
		})
	}
	// Without pages nothing is lost, so a store may start again.
	root := newRoot(t)
	must(t, openAt(t, root).Close())
	must(t, os.Remove(keyFile(t, root).Path))
	openAt(t, root)
}

func TestTheKeyLiesOutsideTheData(t *testing.T) {
	base := newRoot(t)
	home := filepath.Join(base, "home")
	data := filepath.Join(home, ".config", "tmt")
	must(t, os.MkdirAll(data, 0o700))
	must(t, os.Symlink(data, filepath.Join(home, "link")))
	env := func(values map[string]string) func(string) string { return func(k string) string { return values[k] } }
	volume := filepath.Join(base, "volume")
	for _, c := range []struct {
		name, root string
		env        map[string]string
		want       string
		refused    bool
	}{
		{"the user's own", data, nil, filepath.Join(home, ".local/state/tmt/colab-keys/space.key"), false},
		{"a state folder", data, map[string]string{"XDG_STATE_HOME": base + "/state"}, base + "/state/tmt/colab-keys/space.key", false},
		{"a config folder", base + "/conf/tmt", map[string]string{"XDG_CONFIG_HOME": base + "/conf"}, filepath.Join(home, ".local/state/tmt/colab-keys/space.key"), false},
		{"another root", base + "/data", nil, base + "/data.keys/space.key", false},
		{"a state folder in the data", data, map[string]string{"XDG_STATE_HOME": data}, "", true},
		{"a link into the data", data, map[string]string{"XDG_STATE_HOME": home + "/link"}, "", true},
		{"handed in", volume + "/data", map[string]string{KeyFileEnv: "/run/secrets/key"}, "/run/secrets/key", false},
		{"handed in, in the data", volume + "/data", map[string]string{KeyFileEnv: volume + "/data/key"}, "", true},
		{"handed in, on the volume", volume + "/data", map[string]string{KeyFileEnv: volume + "/key"}, "", true},
		{"handed in, relative", volume + "/data", map[string]string{KeyFileEnv: "key"}, "", true},
	} {
		key, err := FindKeyFile(c.root, space, env(c.env), home)
		if (err != nil) != c.refused || err == nil && key.Path != c.want || key.Given != (c.env[KeyFileEnv] != "") {
			t.Errorf("%s: %+v %v", c.name, key, err)
		}
	}
}

// A key that is handed in is never made, also not for an empty store.
func TestAGivenKeyIsOnlyRead(t *testing.T) {
	root := newRoot(t)
	file := KeyFile{Path: filepath.Join(t.TempDir(), "secret"), Given: true}
	if _, err := Open(t.Context(), root, space, file); !strings.Contains(reason(err), "is missing") {
		t.Fatal(err)
	}
	must(t, os.WriteFile(file.Path, bytes.Repeat([]byte{7}, 32), 0o600))
	s, err := Open(t.Context(), root, space, file)
	must(t, err)
	defer s.Close()
	if err = s.ChangeKey(t.Context()); err == nil {
		t.Fatal("a given key was changed")
	}
	// Docker mounts a secret as root's own file that everyone can read.
	for mode, accepted := range map[os.FileMode]bool{0o444: true, 0o400: true, 0o640: true, 0o620: false, 0o602: false} {
		must(t, os.Chmod(file.Path, mode))
		if _, err := file.read(""); (err == nil) != accepted || !accepted && !strings.Contains(reason(err), "only its owner can write") {
			t.Errorf("mode %o: %v", mode, err)
		}
	}
	link := KeyFile{Path: filepath.Join(filepath.Dir(file.Path), "link"), Given: true}
	must(t, errors.Join(os.Chmod(file.Path, 0o444), os.Symlink(file.Path, link.Path)))
	if _, err := link.read(""); err == nil {
		t.Error("a link was followed")
	}
}

// Messages name the file. The key and the check value stay out of them.
func TestNoMessageShowsTheKey(t *testing.T) {
	root := newRoot(t)
	s := openAt(t, root)
	must(t, s.Create(t.Context(), page, now, parts("One"), nil))
	must(t, s.Close())
	file := keyFile(t, root)
	held := []byte("ABCDEFGHIJKLMNOPQRSTUVWXYZ012345")
	must(t, os.WriteFile(file.Path, held, 0o600))
	_, err := Open(t.Context(), root, space, file)
	for _, text := range []string{fmt.Sprint(err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
		if err == nil || strings.Contains(text, string(held[:8])) || strings.Contains(text, proofText) {
			t.Fatal(text)
		}
	}
}

// Both stores have one key, so changing it for one would lock the other.
func TestTheKeyIsNotChangedWhileTheOtherStoreIsThere(t *testing.T) {
	root := newRoot(t)
	pages := openAt(t, root)
	defer pages.Close()
	boards, err := OpenBoards(t.Context(), root, space, keyFile(t, root)) // made after the other was opened
	must(t, err)
	defer boards.Close()
	before, err := os.ReadFile(pages.KeyPath())
	must(t, err)
	for name, s := range map[string]*Store{BoardsName: pages, DatabaseName: boards} {
		if err := s.ChangeKey(t.Context()); !strings.Contains(reason(err), "also opens "+name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if after, err := os.ReadFile(pages.KeyPath()); err != nil || !bytes.Equal(before, after) {
		t.Fatal("the key changed:", err)
	}
}

// Wherever a change of the key stops, one key opens the store afterwards.
func TestAChangeOfTheKeyCanStopAnywhere(t *testing.T) {
	stop := errors.New("stop")
	for name, until := range map[string]func(*Store) error{
		"after the new file": func(s *Store) error { return s.file.write(nextKey, newKey()) },
		"before the commit": func(s *Store) error {
			key := newKey()
			next, _ := newKeys(key)
			err := s.alone(context.Background(), func(tx *sql.Tx) error {
				return errors.Join(s.file.write(nextKey, key), s.reseal(context.Background(), tx, next), stop)
			})
			if errors.Is(err, stop) {
				return nil
			}
			return err
		},
		"after the commit": func(s *Store) error {
			key := newKey()
			next, _ := newKeys(key)
			return s.alone(context.Background(), func(tx *sql.Tx) error {
				return errors.Join(s.file.write(nextKey, key), s.reseal(context.Background(), tx, next))
			})
		},
		"never": func(s *Store) error { return s.ChangeKey(context.Background()) },
	} {
		t.Run(name, func(t *testing.T) {
			root := newRoot(t)
			s := openAt(t, root)
			must(t, s.Create(t.Context(), page, now, parts("One"), nil))
			old, err := os.ReadFile(s.KeyPath())
			must(t, err)
			must(t, until(s))
			must(t, s.Close())
			for range 2 { // and it opens again after that
				s = openAt(t, root)
				if p := load(t, s, page); !strings.Contains(string(p.Parts["block-0"]), "One") {
					t.Fatal("the page is lost")
				}
				must(t, s.Close())
			}
			held, err := os.ReadDir(filepath.Dir(s.KeyPath()))
			must(t, err)
			current, err := os.ReadFile(s.KeyPath())
			must(t, err)
			if changed := !bytes.Equal(old, current); len(held) != 1 || changed != (name == "after the commit" || name == "never") {
				t.Fatal("key files left", held, "changed", changed)
			}
		})
	}
}

func TestABackupNeedsItsKey(t *testing.T) {
	root := newRoot(t)
	s := openAt(t, root)
	must(t, s.Create(t.Context(), page, now, parts("One"), nil))
	copied := filepath.Join(newRoot(t), "colab")
	must(t, os.MkdirAll(copied, 0o700))
	must(t, os.Chmod(filepath.Dir(copied), 0o700))
	path := filepath.Join(copied, DatabaseName)
	moment, file, err := s.Hold(t.Context())
	must(t, err)
	must(t, s.Create(t.Context(), "later", now, parts("Two"), nil)) // nobody waits for the copy
	must(t, os.WriteFile(path, nil, 0o600))
	must(t, errors.Join(moment.Copy(t.Context(), path), moment.Close()))
	key := file.Path
	other, err := Open(t.Context(), filepath.Dir(copied), space, KeyFile{Path: key})
	must(t, err)
	defer other.Close()
	if p := load(t, other, page); !strings.Contains(string(p.Parts["block-0"]), "One") {
		t.Fatal("the copy is another page")
	}
	if pages, err := other.Pages(t.Context()); err != nil || len(pages) != 1 {
		t.Fatal("the copy is not of one moment", pages, err)
	}
	for _, change := range []func() error{
		func() error { return os.WriteFile(key, bytes.Repeat([]byte{7}, 32), 0o600) },
		func() error { return os.Remove(key) },
	} {
		must(t, change())
		if _, _, err = s.Hold(t.Context()); !strings.Contains(reason(err), "a backup would not be complete") {
			t.Fatal(err)
		}
	}
}

func TestAFormerOwnerAndARemovedDeviceCannotSave(t *testing.T) {
	s := openAt(t, newRoot(t))
	ctx := t.Context()
	must(t, s.Create(ctx, page, now, parts("One"), nil))
	former := load(t, s, page)
	p := load(t, s, page)
	step := func(p *Page, number uint64) error {
		return s.Save(ctx, p, []*Step{{Change: Change{Revision: p.Revision + 1, At: now}, Writer: "tab", From: Writer{Device: "laptop", Number: number, Hash: []byte{1}}, Parts: map[string][]byte{"block-0": block("Two")}}})
	}
	if err := s.Know(ctx, p, "tab", "laptop", "", now); !errors.Is(err, ErrDenied) {
		t.Fatal("a device that was never let in", err)
	}
	must(t, s.Admit(ctx, p, "laptop", true))
	if err := s.Know(ctx, former, "tab", "laptop", "", now); !errors.Is(err, ErrDenied) {
		t.Fatal("a former owner notes a writer", err)
	}
	must(t, s.Know(ctx, p, "tab", "laptop", "", now))
	must(t, step(p, 1))
	if err := step(former, 2); !errors.Is(err, ErrNotOwner) {
		t.Fatal("a former owner saved", err)
	}
	if err := step(p, 3); !errors.Is(err, ErrDenied) {
		t.Fatal("a number was left out", err)
	}
	must(t, s.Admit(ctx, p, "laptop", false))
	if err := step(p, 2); !errors.Is(err, ErrDenied) {
		t.Fatal("a removed device saved", err)
	}
	if again := load(t, s, page); again.Revision != 2 || again.Writers["tab"].Number != 1 {
		t.Fatalf("a refused save left something: %+v", again)
	}
}

// Pages that save at once share a transaction, and one that is refused takes
// no other with it.
func TestSavesTogetherStandAlone(t *testing.T) {
	s := openAt(t, newRoot(t))
	pages := make([]*Page, 12)
	for i := range pages {
		id := fmt.Sprintf("10000000-0000-4000-8000-%012d", i)
		must(t, s.Create(t.Context(), id, now, parts("0"), nil))
		pages[i] = load(t, s, id)
		if i%4 == 0 {
			load(t, s, id) // taken over
		}
	}
	failed := make(chan error, len(pages))
	s.saves.turn.Lock() // until all of them wait
	for i, p := range pages {
		go func() {
			err := s.Save(t.Context(), p, []*Step{{Change: Change{Revision: 2, At: now}, Parts: map[string][]byte{"block-0": block(fmt.Sprint(i))}}})
			if errors.Is(err, ErrNotOwner) == (i%4 == 0) {
				err = nil
			} else {
				err = fmt.Errorf("page %d: %v", i, err)
			}
			failed <- err
		}()
	}
	for waiting := 0; waiting < len(pages); {
		s.saves.queue.Lock()
		waiting = len(s.saves.waiting)
		s.saves.queue.Unlock()
	}
	s.saves.turn.Unlock()
	for range pages {
		if err := <-failed; err != nil {
			t.Error(err)
		}
	}
	for i, p := range pages {
		want := uint64(2)
		if i%4 == 0 {
			want = 1
		}
		if again := load(t, s, p.ID); again.Revision != want {
			t.Errorf("page %d is at %d, want %d", i, again.Revision, want)
		}
	}
}

// Other tables need another version, and a way there once a store is in use.
func TestAVersionMeansItsTables(t *testing.T) {
	if got := fmt.Sprintf("%d %x", schemaVersion, sha256.Sum256([]byte(schema))); got != "2 4364322949b1a047efa225cc878a3ed4a366e8177f3f734ca2ebf6db2606a6ff" {
		t.Fatal("the tables changed without a new version, or this line was not updated with it:", got)
	}
}

// The table of pictures belongs to the same version, and only boards.db has it.
func TestOnlyTheBoardsHaveFiles(t *testing.T) {
	if got := fmt.Sprintf("%d %x", schemaVersion, sha256.Sum256([]byte(filesSchema))); got != "2 fce04eacc1e38b4cdfc94a2eed37db9017d83d2e1ebf15392f63606b6789bcb9" {
		t.Fatal("the table changed without a new version, or this line was not updated with it:", got)
	}
	root := newRoot(t)
	pages := openAt(t, root)
	defer pages.Close()
	boards, err := OpenBoards(t.Context(), root, space, keyFile(t, root))
	must(t, err)
	defer boards.Close()
	for s, want := range map[*Store]string{pages: "", boards: "files,files_id"} {
		var got string
		must(t, s.db.QueryRowContext(t.Context(), "SELECT coalesce(group_concat(name),'') FROM (SELECT name FROM sqlite_schema WHERE tbl_name='files' ORDER BY name)").Scan(&got))
		if got != want {
			t.Errorf("%s has %q, want %q", s.path, got, want)
		}
	}
}

// A store of version 1 had no names. It opens with what it kept, and has the
// same tables as a new one.
func TestAStoreFromBeforeTheNamesGoesOn(t *testing.T) {
	root := newRoot(t)
	s := openAt(t, root)
	must(t, s.Create(t.Context(), page, now, parts("One"), map[string]*Trashed{"gone": trash("gone", now+10, "Gone")}))
	store(t, s, load(t, s, page), now, Step{Versions: []Version{{ID: "block-0", Value: block("Old")}}})
	tables := func() (sql string) {
		must(t, s.db.QueryRowContext(t.Context(), "SELECT group_concat(sql,char(10)) FROM (SELECT sql FROM sqlite_schema WHERE sql IS NOT NULL ORDER BY name)").Scan(&sql))
		return sql
	}
	want := tables()
	_, err := s.db.ExecContext(t.Context(), "ALTER TABLE trash DROP COLUMN who;ALTER TABLE versions DROP COLUMN who;PRAGMA user_version=1")
	must(t, err)
	must(t, s.Close())
	s = openAt(t, root)
	if got := tables(); got != want || pragma(t, s, "user_version") != fmt.Sprint(schemaVersion) {
		t.Fatal(got)
	}
	p := load(t, s, page)
	store(t, s, p, now, Step{Versions: []Version{{ID: "block-0", Value: block("Newer"), Who: Who{Name: "One", Agent: true}}}})
	gone, err := s.Trash(t.Context(), p, now)
	must(t, err)
	list, err := s.Versions(t.Context(), p, "block-0", now)
	must(t, err)
	if len(gone) != 1 || gone["gone"].Who != (Who{}) || len(list) != 2 || list[0].Who != (Who{Name: "One", Agent: true}) || list[1].Who != (Who{}) {
		t.Fatal(gone, list)
	}
}

func TestAnotherPageStoreIsNotTouched(t *testing.T) {
	root := newRoot(t)
	s := openAt(t, root)
	_, err := s.db.ExecContext(t.Context(), fmt.Sprint("PRAGMA user_version=", schemaVersion+1))
	must(t, err)
	must(t, s.Close())
	if _, err = Open(t.Context(), root, space, keyFile(t, root)); err == nil || !strings.Contains(err.Error(), "newer Colab") {
		t.Fatal(err)
	}
	must(t, os.Chmod(filepath.Join(root, "colab", DatabaseName), 0o644))
	if _, err = Open(t.Context(), root, space, keyFile(t, root)); err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatal(err)
	}
}

// Together runs each item once, in order, and one call of work at a time.
func TestTogether(t *testing.T) {
	var g Together[int]
	var got []int
	ended := make(chan bool)
	for n := range 200 {
		go func() {
			g.Do(&n, func(all []*int) {
				for _, v := range all {
					got = append(got, *v)
				}
			})
			ended <- true
		}()
	}
	for range 200 {
		<-ended
	}
	slices.Sort(got)
	for n := range 200 {
		if got[n] != n {
			t.Fatal(got)
		}
	}
	if len(got) != 200 || len(g.done) != 0 {
		t.Fatal(len(got), g.done)
	}
}

// A random mix of everything keeps the files free of what was removed.
func TestAfterManyChangesNothingRemovedIsLeft(t *testing.T) {
	root := newRoot(t)
	s := openAt(t, root)
	must(t, s.Create(t.Context(), page, now, parts("One"), nil))
	p := load(t, s, page)
	r := rand.New(rand.NewSource(5))
	at := now
	var dead [][]byte
	live := map[string]bool{}
	for n := range 800 {
		at += uint64(r.Intn(2 * 3600 * 1000))
		id := fmt.Sprint("b", r.Intn(60))
		step := Step{Change: Change{Value: block(strings.Repeat("c", r.Intn(300)))}, KeepFrom: uint64(max(0, n-100))}
		if live[id] {
			step.Parts, step.Trash = map[string][]byte{id: nil}, map[string]*Trashed{id: trash(id, at+KeptFor, strings.Repeat("t", r.Intn(6000)))}
		} else {
			step.Parts, step.Trash = map[string][]byte{id: block(strings.Repeat("p", r.Intn(6000)))}, map[string]*Trashed{id: nil}
			step.Versions = []Version{{ID: id, Value: block(strings.Repeat("v", r.Intn(6000)))}}
		}
		live[id] = !live[id]
		store(t, s, p, at, step)
		if n%200 == 199 {
			rows, err := s.db.QueryContext(t.Context(), "SELECT value FROM trash WHERE until<?1 UNION ALL SELECT value FROM versions WHERE at<?1-?2", int64(at), int64(KeptFor))
			must(t, err)
			for rows.Next() {
				var value []byte
				must(t, rows.Scan(&value))
				dead = append(dead, value)
			}
			must(t, errors.Join(rows.Err(), rows.Close()))
			must(t, s.Expire(t.Context(), at))
			raw := files(t, root)
			for i, value := range dead {
				for from := 12; from+24 <= len(value); from += 24 {
					if bytes.Contains(raw, value[from:from+24]) {
						t.Fatalf("after %d changes removed row %d is still in the files at %d", n+1, i, from)
					}
				}
			}
		}
	}
	if len(dead) < 150 {
		t.Fatal("too few rows were removed", len(dead))
	}
}

// What a crash left between removing rows and cleaning the file goes later.
func TestAnInterruptedRemovalIsFinished(t *testing.T) {
	root := newRoot(t)
	s := openAt(t, root)
	must(t, s.Create(t.Context(), page, now, parts("One"), map[string]*Trashed{"gone": trash("gone", now, strings.Repeat("Gone", 2000))}))
	var value []byte
	must(t, s.db.QueryRowContext(t.Context(), "SELECT value FROM trash").Scan(&value))
	_, err := s.db.ExecContext(t.Context(), "BEGIN; DELETE FROM trash; UPDATE store SET removed=1; COMMIT")
	must(t, err)
	if !bytes.Contains(files(t, root), value[12:36]) {
		t.Fatal("the row has left no trace, so this test shows nothing")
	}
	must(t, s.Expire(t.Context(), now))
	if bytes.Contains(files(t, root), value[12:36]) {
		t.Fatal("the row is still in the files")
	}
}

func BenchmarkExpire(b *testing.B) {
	for _, size := range []int{10, 100} {
		b.Run(fmt.Sprint(size, "MB"), func(b *testing.B) {
			s := openAt(b, newRoot(b))
			for n := range size / 4 {
				kept := map[string]*Trashed{}
				for i := range 1000 {
					kept[fmt.Sprint(i)] = trash("r", now+KeptFor, strings.Repeat("t", 3900))
				}
				must(b, s.Create(b.Context(), fmt.Sprint(n), now, parts("One"), kept))
			}
			must(b, s.Create(b.Context(), page, now, parts("One"), nil))
			p := load(b, s, page)
			for b.Loop() {
				store(b, s, p, now, Step{Trash: map[string]*Trashed{"one": trash("one", now, "t")}})
				must(b, s.Expire(b.Context(), now+1))
			}
		})
	}
}

// The table comes with the first mark, so a Colab from before it opens the file.
func TestAMarkTakesNoNewVersion(t *testing.T) {
	root := newRoot(t)
	open := func() *Store {
		s, err := OpenBoards(t.Context(), root, space, keyFile(t, root))
		must(t, err)
		return s
	}
	s := open()
	must(t, s.Create(t.Context(), page, now, parts("One"), nil))
	tables := func() (n int) {
		must(t, s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_schema WHERE name='kept'").Scan(&n))
		return n
	}
	p, version := load(t, s, page), pragma(t, s, "user_version")
	if tables() != 0 || p.Kept != (Mark{}) {
		t.Fatal(p.Kept)
	}
	want := Mark{Page: "SECRETPAGE", Made: true}
	must(t, s.Keep(t.Context(), p, want))
	must(t, s.Close())
	if bytes.Contains(files(t, root), []byte(want.Page)) {
		t.Fatal("the mark can be read in the file")
	}
	s = open()
	defer s.Close()
	marks, err := s.Marks(t.Context())
	must(t, err)
	if got := load(t, s, page).Kept; got != want || marks[page] != want || tables() != 1 || pragma(t, s, "user_version") != version {
		t.Fatal(got, marks)
	}
	if err = s.Keep(t.Context(), p, want); !errors.Is(err, ErrNotOwner) {
		t.Fatal("a former owner marked the board", err)
	}
	must(t, s.Delete(t.Context(), page))
	var left int
	must(t, s.db.QueryRowContext(t.Context(), "SELECT count(*) FROM kept").Scan(&left))
	if left != 0 {
		t.Fatal("the mark is left")
	}
}
