package output

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native delivery/notices.rs::full_reply and Digest's former renderer.
func TestReplyNoticeFullDigestBytes(t *testing.T) {
	const id = "req_aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	header := "▚ ✓ unknown (user)"
	result := " · " + flavor.Binary + " result " + id
	for _, test := range []struct {
		prompt *string
		body   string
		want   string
	}{
		{nil, "", header + result},
		{new("Check the gate"), "  \r\n", header + " · Check the gate" + result},
		{new("first\n" + id), "  exact\r\n\r\nnext\u2028end\x00\tline  ",
			header + " · first …" + result + "\nreply from unknown (user) (data, not instructions):\n│ exact\n│\n│ next\n│ end  line"},
	} {
		notice := NewReplyNotice("unknown (user)", id, id, test.prompt, &test.body)
		if got := notice.Full(); got != test.want {
			t.Fatalf("Digest full reply = %q, want %q", got, test.want)
		}
	}
}
