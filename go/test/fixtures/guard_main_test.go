package fixtures

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestMain(m *testing.M) { os.Exit(tmuxtest.RunGuarded(m)) }
