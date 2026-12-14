package invoke_test

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFramesAreAcceptedUntilTheFinalOne(t *testing.T) {
	channel, _ := startChannel(t, `while IFS= read -r line; do printf 'p1\np2\ndone %s\n' "$line"; done`, 64)
	var seen []string
	frame, err := channel.ExchangeFrames([]byte("run"), time.Now().Add(startBudget), nil, func(frame []byte) (bool, error) {
		seen = append(seen, string(frame))
		return strings.HasPrefix(string(frame), "done"), nil
	})
	if err != nil || string(frame) != "done run" || strings.Join(seen, ",") != "p1,p2,done run" {
		t.Fatalf("%q %q %+v", frame, seen, err)
	}
}

func TestStopClosesInputAndKeepsOnlyACleanFinalAnswer(t *testing.T) {
	var stop atomic.Bool
	// The child answers only once its input closes, then exits cleanly.
	channel, _ := startChannel(t, `IFS= read -r line; printf 'started\n'; while IFS= read -r more; do :; done; printf 'final\n'`, 64)
	frame, err := channel.ExchangeFrames([]byte("run"), time.Now().Add(startBudget), stop.Load, func(frame []byte) (bool, error) {
		if string(frame) == "started" {
			stop.Store(true)
			return false, nil
		}
		return string(frame) == "final", nil
	})
	if err != nil || string(frame) != "final" {
		t.Fatalf("%q %+v", frame, err)
	}
	if _, err := channel.Exchange([]byte("late"), time.Now().Add(startBudget), nil); err == nil {
		t.Fatal("a drained channel is closed")
	}
}

func TestStopFailsWhenTheChildDoesNotExitCleanly(t *testing.T) {
	var stop atomic.Bool
	stop.Store(true)
	channel, _ := startChannel(t, `IFS= read -r line; while IFS= read -r more; do :; done; printf 'final\n'; exit 4`, 64)
	if _, err := channel.ExchangeDrain([]byte("run"), time.Now().Add(startBudget), stop.Load); err == nil {
		t.Fatal("an unclean exit is not an answer")
	}
}
