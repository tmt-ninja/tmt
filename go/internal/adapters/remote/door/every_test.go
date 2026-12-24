package door

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestEveryRunsUntilItsStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		stop := Every(t.Context(), time.Minute, func() { calls.Add(1) })
		time.Sleep(time.Minute - 1)
		if synctest.Wait(); calls.Load() != 0 {
			t.Fatal("called before the interval")
		}
		time.Sleep(2*time.Minute + 1)
		if synctest.Wait(); calls.Load() != 3 {
			t.Fatalf("%d calls in three minutes", calls.Load())
		}
		stop()
		time.Sleep(time.Hour)
		if calls.Load() != 3 {
			t.Fatal("called after the stop")
		}
	})
}
