package serve

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/test/colabpages/ownerline"
)

// native is the service of this computer, killed for each restart.
func native(t *testing.T) *ownerline.Carrier {
	t.Helper()
	s := &sharer{t: t, dir: newShareFolder(t)}
	kill := s.killedShare()
	here := func() shares.Workspace { return shares.Workspace{Name: "home", Address: s.base, Key: s.ownerKey} }
	return &ownerline.Carrier{Workspace: here(), Restart: func() shares.Workspace {
		kill()
		kill = s.killedShare()
		return here()
	}}
}

func TestOwnerLine(t *testing.T) {
	t.Run("Native", func(t *testing.T) { ownerline.Run(t, native) })
	t.Run("Hosted", func(t *testing.T) { ownerline.Run(t, ownerline.Hosted) })
}
