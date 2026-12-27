package serve

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// guestRemote is a Remote that invites the guest member. It revokes once the
// file "up" is there, and keeps what it was asked in "asked".
func guestRemote(t *testing.T) (core, dir string) {
	t.Helper()
	dir = t.TempDir()
	core = filepath.Join(dir, "core")
	must(t, clitest.LinkScript(core, fmt.Sprintf(`#!/bin/sh
echo "$*" >> '%[1]s/asked'
case "$*" in
"remote members invite Sam --role user --json") echo '{"inviteId":"%[2]s","memberId":"%[3]s","expiresAtMs":%[4]d,"url":"https://hub.example/r/x/join#SECRET"}' ;;
"remote members revoke %[3]s --json") [ -e '%[1]s/up' ] || exit 1; echo '{"state":"committed","member":{"memberId":"%[3]s","revokedAtMs":5}}' ;;
"ls --json") echo '{"identities":[]}' ;;
*) exit 1 ;;
esac
`, dir, id(88), id(guestMember), time.Now().Add(time.Hour).UnixMilli())))
	return core, dir
}

func (f *fixture) guestAction(t *testing.T, n int, operation string, payload object, want int) object {
	t.Helper()
	return f.guestActionOn(t, id(1), n, operation, payload, want)
}

func (f *fixture) guestActionOn(t *testing.T, page string, n int, operation string, payload object, want int) object {
	t.Helper()
	seed := [32]byte{4}
	raw := wire(t, payload)
	now := uint64(time.Now().UnixMilli())
	r := colabmodel.ManagementRequest{Space: f.Space(), Page: page, OperationID: id(n), Operation: operation, Payload: raw, SenderDevice: id(4), IssuedAt: now, ExpiresAt: now + 60_000}
	input, err := r.Encode()
	must(t, err)
	body := wire(t, object{"request": encode(input), "payload": encode(raw), "signature": encode(ed25519.Sign(ed25519.NewKeyFromSeed(seed[:]), input))})
	var got object
	must(t, json.Unmarshal(f.request(t, "POST", BrowserManagementPath, body, device(t, 4), want), &got))
	return got
}

func TestTheOwnerInvitesOnePersonAndRemovesThem(t *testing.T) {
	core, dir := guestRemote(t)
	f := typedFixture(t)
	f.core = core
	if got := f.guestAction(t, 100, "guest.read", object{}, 200); got["guest"].(object)["unavailable"] != "not-a-hub" {
		t.Fatal(got)
	}
	f.guestAction(t, 101, "guest.invite", object{"name": "Sam"}, 403)
	must(t, f.allowGuests(t.Context()))

	f.keepsBoard(t, 9, id(1))
	if refused := f.guestActionOn(t, id(9), 99, "guest.invite", object{"name": "Sam"}, 409); refused["code"] != "COLAB_SHARE_BOARD" {
		t.Fatal(refused)
	}

	f.guestAction(t, 102, "guest.invite", object{"name": "--owner"}, 400)
	invited := f.guestAction(t, 103, "guest.invite", object{"name": " Sam "}, 200)
	person, _ := invited["guest"].(object)["person"].(object)
	if invited["url"] != "https://hub.example/r/x/join#SECRET" || person["id"] != id(guestMember) || person["state"] != "invited" || person["name"] != "Sam" {
		t.Fatal(invited)
	}
	if again := f.guestAction(t, 104, "guest.read", object{}, 200); again["url"] != nil || strings.Contains(string(wire(t, again)), "SECRET") {
		t.Fatal("the link is shown again", again)
	}
	if refused := f.guestAction(t, 105, "guest.invite", object{"name": "Sam"}, 409); refused["code"] != "GUEST_TAKEN" {
		t.Fatal(refused)
	}
	g := f.guestTab(t)
	g.join()
	if joined := f.guestAction(t, 106, "guest.read", object{}, 200)["guest"].(object)["person"].(object); joined["state"] != "joined" || joined["expiresAt"] != nil {
		t.Fatal(joined)
	}

	// Remote is away. The access ends all the same.
	for n := range 2 {
		gone := f.guestAction(t, 107+n, "guest.remove", object{"memberId": id(guestMember)}, 200)["guest"].(object)
		if gone["person"] != nil || gone["cleaning"] != true {
			t.Fatal(gone)
		}
	}
	if took := g.closed(); took > time.Second {
		t.Fatal(took)
	}
	f.guestAction(t, 109, "guest.remove", object{"memberId": id(72)}, 403) // nobody's
	f.revokeGuests(t.Context())
	if v, err := f.guestView(t.Context(), id(1)); err != nil || v["cleaning"] != true {
		t.Fatal(v, err)
	}
	must(t, os.WriteFile(filepath.Join(dir, "up"), nil, 0o600))
	f.revokeGuests(t.Context())
	if v, err := f.guestView(t.Context(), id(1)); err != nil || v["cleaning"] != false {
		t.Fatal(v, err)
	}
	asked, err := os.ReadFile(filepath.Join(dir, "asked"))
	must(t, err)
	f.revokeGuests(t.Context())
	if later, err := os.ReadFile(filepath.Join(dir, "asked")); err != nil || !bytes.Equal(later, asked) {
		t.Fatalf("Remote is asked again after it confirmed: %s", later)
	}
}

func fileProps(file string) object {
	return object{"variant": "file", "files": []any{object{"name": "notes.txt", "href": "colab-attachment:" + file}}}
}

func TestAnInviteWithoutAGrantIsTakenBack(t *testing.T) {
	core, dir := guestRemote(t)
	must(t, os.WriteFile(filepath.Join(dir, "up"), nil, 0o600))
	f := typedFixture(t)
	f.core = core
	must(t, f.allowGuests(t.Context()))
	f.invite(t, guestMember)
	must(t, f.removeGuest(t.Context(), id(1), id(guestMember)))
	f.guestAction(t, 110, "guest.invite", object{"name": "Sam"}, 409) // this member was removed before
	asked, err := os.ReadFile(filepath.Join(dir, "asked"))
	must(t, err)
	if !strings.Contains(string(asked), "members revoke "+id(guestMember)) {
		t.Fatalf("%s", asked)
	}
}

func TestAGuestReadsOnlyTheFilesThatThePageShows(t *testing.T) {
	core := filepath.Join(t.TempDir(), "core")
	must(t, clitest.LinkScript(core, `#!/bin/sh
case "$*" in
"remote status --machine --json") echo '{"running":true,"origin":"http://127.0.0.1:51234","path":"/r/abcdefghijklmnop","machineId":"00000000-0000-4000-8000-000000000099"}';;
"ls --json") echo '{"identities":[]}' ;;
*) exit 1;;
esac
`))
	reports := withPageStore(t)
	ctx := t.Context()
	f := startWithCore(t, core)
	f.register(t, 4)
	for _, page := range []int{1, 9} {
		must(t, f.owner.Create(ctx, id(page), f.local, object{"html": "", "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": object{}}))
	}
	f.command(t, object{"op": "insert", "id": id(typedBlock), "type": "paragraph", "text": "Start."})
	must(t, f.allowGuests(ctx))
	f.invite(t, guestMember)
	store, err := remotestore.OpenServing(ctx, f.root)
	must(t, err)
	defer func() { must(t, store.Close()) }()
	hub, err := objecthub.Open(ctx, store, "127.0.0.1:51234", "/r/abcdefghijklmnop")
	must(t, err)
	defer func() { must(t, hub.Close()) }()
	_, err = hub.Activate(ctx, "colab")
	must(t, err)
	client := settle(func() *objectchannel.Client { c, _ := f.objects.Current(); return c }, func(c *objectchannel.Client) bool { return c != nil })
	if client == nil {
		t.Fatal("no object peer")
	}
	attach := func(page int, text string) string {
		slots, err := f.slots()
		must(t, err)
		slot, err := slots.Stage(id(page), "notes.txt", "", []byte(text), uint64(time.Now().UnixMilli()))
		must(t, err)
		digest := sha256.Sum256([]byte(text))
		file, err := slots.Attach(ctx, slot, &digest, nativePage{f.Server}, client)
		must(t, err)
		return file.Descriptor.AttachmentID
	}
	shown, unshown, other := attach(1, "shown"), attach(1, "on no block"), attach(9, "another page's")
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": fileProps(shown)})

	h := contextHeader(t, memberContext(guestMember, guestPhone))
	if got := string(f.request(t, "GET", guestPath+"/files/"+shown, nil, h, 200)); got != "shown" {
		t.Fatal(got)
	}
	want := string(f.request(t, "GET", "/api/pages", nil, h, 403))
	for name, file := range map[string]string{"a file on no block": unshown, "another page's file": other, "a file that is not there": id(97)} {
		if got := string(f.request(t, "GET", guestPath+"/files/"+file, nil, h, 403)); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
	// Naming a file on this page does not open it.
	g := f.guestTab(t)
	g.join()
	for file, code := range map[string]string{other: "COLAB_INVALID", id(97): "COLAB_INVALID", unshown: "COLAB_GUEST"} {
		g.send(insertFile(file))
		var refused object
		if g.next("page-refused", &refused); refused["code"] != code {
			t.Fatal(refused)
		}
	}
	if len(*reports) != 0 {
		t.Fatal(*reports)
	}
	must(t, f.removeGuest(ctx, id(1), id(guestMember)))
	f.request(t, "GET", guestPath+"/files/"+shown, nil, h, 403)
}
