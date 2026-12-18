package remotestore

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) {
	os.Exit(clitest.RunGuarded(m, os.Getenv("TMT_TEST_MANAGEMENT_PHASE") != "" || os.Getenv("TMT_TEST_DOOR_OP") != "" ||
		os.Getenv("TMT_REMOTE_STORE_PEER_ACTION") != ""))
}
