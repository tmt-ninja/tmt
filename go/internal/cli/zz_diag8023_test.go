package cli

import (
	"fmt"
	"testing"
)

// DIAGNOSTIC #8023, not for merge: repeat the reader test on hosted Linux.
func TestDiag8023ReaderRepeat(t *testing.T) {
	for i := range 150 {
		t.Run(fmt.Sprint(i), TestClaudeChannelReaderProcess)
	}
}
