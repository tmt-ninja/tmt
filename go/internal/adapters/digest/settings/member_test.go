package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestMemberSettingsKeepExistingFormsAndUnknownFields(t *testing.T) {
	const other = "30000000-0000-4000-8000-000000000001"
	const prefix = "# keep the header\ndefault = '30m'\nflushCount = 5\nfuture = 'keep'\n"
	wait, count := uint64(90_000), uint64(3)
	for _, row := range []struct{ name, contents string }{
		{"new member", "[members." + other + "]\nmode = 'off'\n"},
		{"section", "[members." + fixtureMember + "]\nmode = 'off'\nunknown = 'preserve'\n" +
			"[members." + fixtureMember + ".extra]\nkey = 42\n[members." + other + "]\nmode = 'off'\n"},
		{"dotted", "members." + fixtureMember + ".mode = 'off'\nmembers." + fixtureMember + ".unknown = 'preserve'\n" +
			"members." + other + ".mode = 'off'\n"},
		{"inline members", "members = { " + fixtureMember + " = { mode = 'off', unknown = 'preserve' }, " + other + " = { mode = 'off' } }\n"},
		{"inline dotted", "members = { " + fixtureMember + ".mode = 'off', " + fixtureMember + ".unknown = 'preserve', " + other + ".mode = 'off' }\n"},
		{"inline row", "[members]\n" + fixtureMember + " = { mode = 'off', unknown = 'preserve' }\n" + other + " = { mode = 'off' }\n"},
	} {
		t.Run(row.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "digest.toml")
			if err := os.WriteFile(path, []byte(prefix+row.contents), 0600); err != nil {
				t.Fatal(err)
			}
			read := func() map[string]any {
				t.Helper()
				b, err := os.ReadFile(path)
				if err != nil || !strings.HasPrefix(string(b), prefix) {
					t.Fatalf("unrelated root text changed: %s, %v", b, err)
				}
				var doc map[string]any
				if err := toml.Unmarshal(b, &doc); err != nil {
					t.Fatalf("invalid written document: %s: %v", b, err)
				}
				members, ok := doc["members"].(map[string]any)
				if !ok {
					t.Fatalf("no members table: %s", b)
				}
				return members
			}
			save := func(edit MemberEdit, want string) {
				t.Helper()
				edit.Identity = fixtureMember
				config, effective, failure := SaveMember(t.Context(), path, edit)
				if failure != nil || effective != want || config.FlushCount != 5 {
					t.Fatalf("member edit %+v = %+v, %q, %+v", edit, config, effective, failure)
				}
			}
			save(MemberEdit{Mode: "auto", Setter: fixtureSetter, AtMs: 7, MaxWaitMs: &wait, MaxCount: &count}, "auto")
			got := read()[fixtureMember].(map[string]any)
			if got["mode"] != "auto" || got["setByIdentityId"] != fixtureSetter || got["setAtMs"] != int64(7) ||
				got["maxWait"] != "90s" || got["maxCount"] != int64(3) {
				t.Fatalf("auto configuration: %+v", got)
			}
			if row.name != "new member" && got["unknown"] != "preserve" {
				t.Fatalf("unknown field changed: %+v", got)
			}
			save(MemberEdit{Mode: "auto", AtMs: 8}, "auto")
			got = read()[fixtureMember].(map[string]any)
			if got["maxWait"] != "90s" || got["maxCount"] != int64(3) || got["setByIdentityId"] != nil {
				t.Fatalf("retained caps or cleared setter mismatch: %+v", got)
			}
			save(MemberEdit{Mode: "20", AtMs: 9}, "20s")
			got = read()[fixtureMember].(map[string]any)
			if got["mode"] != "20s" || got["maxWait"] != nil || got["maxCount"] != nil {
				t.Fatalf("fixed-mode configuration: %+v", got)
			}
			save(MemberEdit{Mode: "default", AtMs: 10}, "30m")
			members := read()
			if members[fixtureMember] != nil || members[other].(map[string]any)["mode"] != "off" {
				t.Fatalf("inheritance changed the wrong member: %+v", members)
			}
		})
	}
}

func TestLowPriorityMaxWait(t *testing.T) {
	path := filepath.Join(t.TempDir(), "digest.toml")
	if (TickSettings{}).LowMaxWaitMs("") != 3_600_000 {
		t.Fatal("default low maximum wait")
	}
	if err := os.WriteFile(path, []byte("lowInterval='2m'\n[members."+fixtureMember+"]\nmode='auto'\nlowInterval='30s'\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, fail := LoadForTick(path)
	if fail != nil || cfg.LowMaxWaitMs("") != 120000 || cfg.LowMaxWaitMs(fixtureMember) != 30000 {
		t.Fatalf("%+v %v", cfg, fail)
	}
	for _, bad := range []string{"29999ms", "3600001ms"} {
		if err := os.WriteFile(path, []byte("lowInterval='"+bad+"'\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, fail := LoadForTick(path); fail == nil {
			t.Fatalf("accepted lowInterval %q", bad)
		}
	}
}
