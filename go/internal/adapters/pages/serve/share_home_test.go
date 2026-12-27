//go:build colabshare

package serve

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/test/colabpages/ownerline"
)

// brings asks once for the page that another computer shared.
func (f *fixture) brings(t *testing.T, remote string) (object, error) {
	t.Helper()
	raw, err := json.Marshal(object{"version": 1, "page": remote, "operation": "share.home", "payload": object{"workspace": "home"}})
	must(t, err)
	out, err := f.sharingCommand(t.Context(), raw)
	if err != nil {
		return nil, err
	}
	return out.(object), nil
}

// joins gives a Colab the service behind address.
func (f *fixture) joins(t *testing.T, service *ownerline.Carrier, address string) {
	t.Helper()
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		err := w.Add(shares.Workspace{Name: "home", Address: address, Key: service.Key})
		w.List[0].Hosted, w.List[0].Access, w.List[0].Registration = service.Hosted, service.Access, service.Registration
		return err
	})
	must(t, err)
}

func (f *fixture) sharedAs(t *testing.T) shares.Page {
	t.Helper()
	list, err := shares.Read(f.root)
	must(t, err)
	p, err := list.Page(id(1))
	must(t, err)
	return p
}

// Whatever is cut off, another try ends with one page here, whole, and none there.
func TestAPageOfAnotherComputerComesHomeAsANewOne(t *testing.T) {
	for name, fresh := range map[string]func(*testing.T) *ownerline.Carrier{"Native": native, "Hosted": ownerline.Hosted} {
		for _, how := range []string{unsent, unheard, restarts} {
			t.Run(name+"/"+strings.ReplaceAll(how, " ", "-"), func(t *testing.T) { othersEachStep(t, fresh(t), how) })
		}
	}
}

func othersEachStep(t *testing.T, service *ownerline.Carrier, how string) {
	before, attach := withFiles(t)
	photo := attach("plan.png", picture)
	before.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": object{"images": []any{object{"src": "colab-attachment:" + photo, "alt": "Plan"}}}})
	now, _ := withFiles(t)
	line := &cutLine{t: t, service: service}
	between := httptest.NewServer(line)
	t.Cleanup(between.Close)
	before.joins(t, service, between.URL)
	now.joins(t, service, between.URL)

	steps := 0
	for n, more := 1, true; more; n++ {
		if n == 20 {
			t.Fatal("no end of the steps")
		}
		service.Workspace = service.Restart() // on a new day of a hosted one
		before.asks(t, line, "share.start", `{"workspace":"home"}`, func() {})
		p := before.sharedAs(t)
		agent := ownerline.OpenAgent(t, service.Workspace, p)
		if ok, raw := ownerline.Tool(t, service.Workspace, p, agent, "comment", object{"block": id(typedBlock), "body": "Said there"}); !ok {
			t.Fatal(raw)
		}

		line.arm(how, n)
		var out object
		var err error
		for range 3 {
			if out, err = now.brings(t, p.Remote); err == nil && out["undeleted"] == nil {
				break
			}
			if err != nil {
				continue
			}
			// All is home. What is written here now stays.
			at := colabmodel.NewGeneratedID()
			now.writes(t, str(out["saved"]), object{"op": "insert", "id": at, "type": "paragraph", "text": "Mine since."})
		}
		cut := line.was()
		must(t, err)
		if more = cut != ""; more {
			steps++
		}
		if out["undeleted"] != nil {
			t.Fatalf("%s at %q: %v", how, cut, out)
		}
		if s := ownerline.StateOf(t, service.Workspace, p.Remote); s.State != ownerline.Retired {
			t.Fatalf("%s at %q: home, and there it is %+v", how, cut, s)
		}
		v, err := now.owner.Read(t.Context(), str(out["saved"]))
		must(t, err)
		raw, err := json.Marshal(v.Content["blocks"])
		must(t, err)
		for _, want := range []string{"Start.", "Said there", photo} {
			if bytes.Count(raw, []byte(want)) != 1 {
				t.Fatalf("%s at %q: %q is not there once: %s", how, cut, want, raw)
			}
		}
		if v.Content["meta"].(object)["title"] != "Plan" || !bytes.Equal(now.pictureIn(t, str(out["saved"]), id(12)), picture) {
			t.Fatalf("%s at %q: another title or picture", how, cut)
		}
		list, err := shares.Read(now.root)
		must(t, err)
		if len(list.Pages)+len(list.Unconfirmed) != 0 {
			t.Fatalf("%s at %q: left over: %+v", how, cut, list)
		}
		// The computer before opens its own page again without the service.
		if _, err = before.applySharing(t.Context(), "share.stop", id(1), []byte(`{"keepLocal":true,"confirmed":true}`)); err != nil {
			t.Fatal(err)
		}
	}
	if steps < 4 {
		t.Fatal("cuts:", steps)
	}
	t.Log("cuts:", steps)
}

func TestOnlyPagesOfAnotherComputerComeHomeAsNewOnes(t *testing.T) {
	for name, fresh := range map[string]func(*testing.T) *ownerline.Carrier{"Native": native, "Hosted": ownerline.Hosted} {
		t.Run(name, func(t *testing.T) { onlyOthers(t, fresh(t)) })
	}
}

func onlyOthers(t *testing.T, service *ownerline.Carrier) {
	f, _ := withFiles(t)
	f.joins(t, service, service.Address)
	if _, err := f.applySharing(t.Context(), "share.start", id(1), []byte(`{"workspace":"home"}`)); err != nil {
		t.Fatal(err)
	}
	p := f.sharedAs(t)
	for remote, code := range map[string]string{p.Remote: "COLAB_SHARE_EXISTS", colabmodel.NewGeneratedID(): "COLAB_SHARE_LOST"} {
		if _, err := f.brings(t, remote); !strings.Contains(fmt.Sprintf("%+v", err), code) {
			t.Errorf("%s: %+v", code, err)
		}
	}
	if s := ownerline.StateOf(t, service.Workspace, p.Remote); s.State != ownerline.Live {
		t.Fatal(s)
	}
	mine, err := shares.Read(f.root)
	must(t, err)
	if others, err := service.Others(t.Context(), mine); err != nil || len(others) != 0 {
		t.Fatalf("its own page as another's: %v %v", others, err)
	}
	// Another computer sees it, also when this one began to take it home.
	for range 2 {
		others, err := service.Others(t.Context(), shares.Workspaces{})
		must(t, err)
		if len(others) != 1 || others[0] != (shares.Online{ID: p.Remote, Title: "Plan"}) {
			t.Fatal(others)
		}
		_, err = service.Freeze(t.Context(), p)
		must(t, err)
	}
}

// A computer that was too busy for the text puts the comments nowhere else for it.
func TestABusyComputerTakesAPageHomeLaterAsItIs(t *testing.T) {
	service := native(t)
	before, _ := withFiles(t)
	now, _ := withFiles(t)
	before.joins(t, service, service.Address)
	now.joins(t, service, service.Address)
	if _, err := before.applySharing(t.Context(), "share.start", id(1), []byte(`{"workspace":"home"}`)); err != nil {
		t.Fatal(err)
	}
	p := before.sharedAs(t)
	if ok, raw := ownerline.Tool(t, service.Workspace, p, ownerline.OpenAgent(t, service.Workspace, p), "comment", object{"block": id(typedBlock), "body": "Said there"}); !ok {
		t.Fatal(raw)
	}
	must(t, now.owner.Decoder.SetDeadline(time.Nanosecond))
	if out, err := now.brings(t, p.Remote); !strings.Contains(fmt.Sprintf("%+v", err), "COLAB_SHARE_UNFINISHED") {
		t.Fatal("no time:", out, err) // which the command answers by going on
	}
	must(t, now.owner.Decoder.SetDeadline(heldDeadline))
	out, err := now.brings(t, p.Remote)
	must(t, err)
	if out["comments"] != nil || out["undeleted"] != nil {
		t.Fatal(out)
	}
	v, err := now.owner.Read(t.Context(), str(out["saved"]))
	must(t, err)
	if raw, _ := json.Marshal(v.Content["blocks"]); bytes.Count(raw, []byte("Said there")) != 1 {
		t.Fatal(string(raw))
	}
}
