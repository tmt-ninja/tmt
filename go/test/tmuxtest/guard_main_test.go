package tmuxtest

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) { os.Exit(RunGuarded(m)) }
