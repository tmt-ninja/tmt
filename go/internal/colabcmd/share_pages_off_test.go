//go:build !colabshare

package colabcmd

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func TestAReleasedBuildHasNoCommandOfTheShareService(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Plan", "--no-open")["pageId"].(string)
	for _, args := range [][]string{
		{"hosted", "deploy", "home"},
		{"hosted", "access", "home"},
		{"workspace", "add", "home"},
		{"workspace", "ls"},
		{"ls"},
		{"start", id},
		{"start", id, "home"},
		{"address", id, "view"},
		{"url", id, "1"},
		{"end", id, "1"},
		{"stop", id},
	} {
		if known, err := c.shareService(t.Context(), args); known || err != nil {
			t.Error(args, known, err)
		}
		if err := c.local(t.Context(), append([]string{"share"}, args...)); !errors.Is(err, colabstore.ErrInvalid) {
			t.Error(args, err)
		}
	}
	var out, stderr bytes.Buffer
	if code := Run([]string{"share-service", "--port", "0"}, strings.NewReader(""), &out, &stderr, nil); shareService != nil || code == 0 || out.Len() != 0 {
		t.Error(code, out.String(), stderr.String())
	}
}
