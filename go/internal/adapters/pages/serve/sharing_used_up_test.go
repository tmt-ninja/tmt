//go:build colabshare

package serve

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/shares"
	"github.com/tmt-ninja/tmt/go/test/colabpages/ownerline"
)

// The day of a hosted service is used up before a page comes home, or after any
// answer on the way. Nobody opens the page there any more, and it comes home at once.
func TestAPageComesHomeAfterTheDayWasUsedUp(t *testing.T) {
	t.Run("Hosted", func(t *testing.T) {
		service := ownerline.Hosted(t)
		f, _ := withFiles(t)
		line := &cutLine{t: t, service: service}
		between := httptest.NewServer(line)
		t.Cleanup(between.Close)
		_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
			err := w.Add(shares.Workspace{Name: "home", Address: between.URL, Key: service.Key})
			w.List[0].Hosted, w.List[0].Access, w.List[0].Registration = true, service.Access, service.Registration
			return err
		})
		must(t, err)
		steps := 0
		for n := 0; ; n++ {
			if n == 20 {
				t.Fatal("no end of the steps")
			}
			service.Workspace = service.Restart() // the next day
			if _, err := f.applySharing(t.Context(), "share.start", id(1), []byte(`{"workspace":"home"}`)); err != nil {
				t.Fatal(err)
			}
			list, err := shares.Read(f.root)
			must(t, err)
			p, err := list.Page(id(1))
			must(t, err)
			written := fmt.Sprintf("Written there %d.", n)
			insert := object{"ops": []any{object{"op": "insert", "id": id(2000 + n), "type": "paragraph", "text": written}}}
			if ok, raw := ownerline.Tool(t, service.Workspace, p, p.Addresses[0], "edit_blocks", insert); !ok {
				t.Fatal(raw)
			}
			used := false
			usedUp := func() { used, service.Workspace = true, service.UsedUp() }
			if n == 0 {
				usedUp()
				if ok, raw := ownerline.Tool(t, service.Workspace, p, p.Addresses[0], "read_page", nil); ok || !strings.HasPrefix(raw, "429 ") || !strings.Contains(raw, "SHARE_DAILY_LIMIT") {
					t.Fatal("the day is not used up:", raw)
				}
			}
			line.Lock()
			line.after, line.heard = n, usedUp // never with 0
			line.Unlock()
			_, err = f.applySharing(t.Context(), "share.stop", id(1), []byte(`{}`))
			line.Lock()
			line.after = 0
			line.Unlock()
			if err != nil {
				t.Fatalf("after answer %d: %v", n, err)
			}
			home := false
			for _, b := range f.blocks(t) {
				home = home || text(b) == written
			}
			if list, err = shares.Read(f.root); err != nil || !home || f.owner.Away.Has(id(1)) || len(list.Pages)+len(list.Unconfirmed) != 0 {
				t.Fatalf("after answer %d: text %t, %+v, %v", n, home, list, err)
			}
			if at := ownerline.StateOf(t, service.Workspace, p.Remote); at.State != ownerline.Retired {
				t.Fatalf("after answer %d: there it is %+v", n, at)
			}
			if !used {
				break
			}
			if code, raw := ownerline.Ask(t, service.Workspace, "GET", "/owner/pages", service.Key, nil); code != 200 || !strings.Contains(string(raw), `"publishing":"daily"`) {
				t.Fatalf("after answer %d the day is not used up: %d %s", n, code, raw)
			}
			steps++
		}
		if steps < 5 { // before the first, freeze, end, fetch, delete
			t.Fatal("steps:", steps)
		}
	})
}
