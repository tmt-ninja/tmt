package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestCodexChannelRequiresConfigBeforeLaunchingAnything(t *testing.T) {
	world := t.TempDir()
	root := home.Root{Dir: world, Config: filepath.Join(world, "config.json")}
	t.Chdir(world)
	fake := filepath.Join(world, "codex")
	called := filepath.Join(world, "called")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n: > "+core.CommandWord(called)+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	inv, failure := parse([]string{"run", "--channel", "Worker", fake, "unsupported-operation"})
	if failure != nil {
		t.Fatal(failure)
	}
	if _, failure := prepareRun(t.Context(), root, inv); failure == nil || failure.Code != "CHANNEL_DISABLED" {
		t.Fatalf("channel disabled: %v", failure)
	}
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, failure := prepareRun(t.Context(), root, inv); failure == nil || failure.Code != "CHANNEL_UNSUPPORTED" {
		t.Fatalf("unsupported arguments: %v", failure)
	}
	if _, err := os.Stat(called); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused channel started a provider: %v", err)
	}
}

func TestClaimedCodexChannelCanReachPasteOnlyWhenUnsupported(t *testing.T) {
	for _, tc := range []struct {
		channel channel.SendOutcome
		result  ports.DeliveryOutcome
		paste   int
		denied  bool
	}{
		{channel.SendQueued, ports.DeliveryDelivered, 0, false},
		{channel.SendDenied, ports.DeliveryNotStarted, 0, true},
		{channel.SendUnsupported, ports.DeliveryDelivered, 1, false},
		{channel.SendUncertain, ports.DeliveryUncertain, 0, false},
		{channel.SendUnacknowledged, ports.DeliveryUncertain, 0, false},
	} {
		sends, pastes := 0, 0
		host := liveTalkHost{
			codexSend: func(_ context.Context, _ home.Root, _ delivery.PasteTarget, text string) channel.SendResult {
				sends++
				if text != "exact frame" {
					t.Fatalf("channel changed the frame: %q", text)
				}
				return channel.SendResult{Outcome: tc.channel}
			},
			deliver: func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (ports.DeliveryOutcome, error) {
				pastes++
				return ports.DeliveryDelivered, nil
			},
		}
		thread := "60000000-0000-4000-8000-000000000001"
		target := delivery.PasteTarget{Binding: &core.Binding{Session: core.BindingSessionState{ProviderSessionID: &thread}}}
		got, err := host.deliverLiveInput(t.Context(), home.Root{}, target, ports.DeliveryInput{Text: "exact frame"}, codex.Driver{})
		if got != tc.result || sends != 1 || pastes != tc.paste || errors.Is(err, errCodexChannelDelivery) != tc.denied {
			t.Errorf("channel %v: got %v, %v; sends=%d pastes=%d", tc.channel, got, err, sends, pastes)
		}
	}
}
