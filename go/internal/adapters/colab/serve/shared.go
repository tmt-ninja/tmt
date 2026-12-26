package serve

import (
	"encoding/json"
	"log"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
)

// SharingPath takes what a person's tmt colab share asks for.
const SharingPath = local + "share"

// sharedCode refuses a change to a page that is shared: its text is on the share
// service until the sharing stops.
const sharedCode = "COLAB_SHARED"

// topicCode refuses a change to the page of an archived topic.
var topicCode = pageowner.ErrTopic.Error()

// knowShared has the changes to shared pages refused from the first one on.
func (s *Server) knowShared(root string) {
	s.owner.Away = &pageowner.Away{}
	if s.owner.Pages != nil {
		s.owner.Pages.Refuse(s.owner.Away)
	}
	list, err := shares.Read(root)
	if err != nil {
		// Without the file no sharing can stop either, so no text comes back
		// over a change that is made here.
		log.Printf("colab: cannot read which pages are shared: %v", err)
		return
	}
	for _, p := range list.Pages {
		s.owner.Away.Set(p.ID, true)
	}
}

func refusalCode(reply []byte) string {
	var refusal struct{ Code string }
	_ = json.Unmarshal(reply, &refusal)
	return refusal.Code
}
