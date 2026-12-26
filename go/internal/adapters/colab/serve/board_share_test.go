//go:build colabshare

package serve

import (
	"errors"
	"testing"
)

func TestThePageOfAWhiteboardGoesToNoService(t *testing.T) {
	f, h := sharingFixture(t)
	f.keepsBoard(t, 9, id(1))
	read, err := f.applySharing(t.Context(), "share.read", id(9), []byte(`{}`))
	must(t, err)
	if view := read["share"].(object); view["unavailable"] != "board" || view["goes"] != nil {
		t.Fatal(view)
	}
	_, err = f.applySharing(t.Context(), "share.start", id(9), []byte(`{"workspace":"home"}`))
	if refused := (codedError{}); !errors.As(err, &refused) || refused.code != "COLAB_SHARE_BOARD" || len(h.pages) != 0 {
		t.Fatal(err, h.pages)
	}
}
