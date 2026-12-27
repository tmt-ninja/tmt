package serve

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// An export sends the exact reference it took from the page; it must reach
// the serve as that object, not as an encoded string.
func TestAnExportReferenceReachesTheServeAsItsSelector(t *testing.T) {
	id := "01234567-89ab-4def-8123-456789abcdef"
	sel := colabmodel.AttachmentSelector{Kind: "document-current", AttachmentID: id, DescriptorHash: strings.Repeat("ab", 32), ContentRevision: "v1:" + strings.Repeat("cd", 32)}
	reference, err := sel.JSON()
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(AttachReadRequest{Version: 1, Page: id, Reference: reference})
	if err != nil {
		t.Fatal(err)
	}
	var req AttachReadRequest
	if err := strict(body, &req); err != nil {
		t.Fatal(err)
	}
	got, err := colabmodel.ParseAttachmentSelector(req.Reference)
	if err != nil || got != sel {
		t.Fatalf("%s: %v %+v", body, err, got)
	}
}

// The largest file reads back through one local reply.
func TestTheLargestAttachmentReadFitsOneLocalReply(t *testing.T) {
	data := make([]byte, colabmodel.AttachmentPlaintextBytes)
	reply, err := json.Marshal(AttachmentRead{Reference: json.RawMessage(`{}`), Bytes: encode(data)})
	if err != nil {
		t.Fatal(err)
	}
	if len(reply) > ipcReplyBytes {
		t.Fatal(len(reply))
	}
}
