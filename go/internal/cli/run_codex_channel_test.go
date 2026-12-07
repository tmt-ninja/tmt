package cli

import (
	"context"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/providerconfig"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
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
	if _, failure := prepareRun(t.Context(), root, inv, runCallerHosts{}, providerconfig.Config{}); failure == nil || failure.Code != "CHANNEL_DISABLED" {
		t.Fatalf("channel disabled: %v", failure)
	}
	if err := os.WriteFile(root.Config, []byte(`{"experimental":{"channel":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, failure := prepareRun(t.Context(), root, inv, runCallerHosts{}, providerconfig.Config{}); failure == nil || failure.Code != "CHANNEL_UNSUPPORTED" {
		t.Fatalf("unsupported arguments: %v", failure)
	}
	if _, err := os.Stat(called); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused channel started a provider: %v", err)
	}
}

func TestClaimedChannelCanReachPasteOnlyWhenUnsupported(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) { verifyClaimedChannelFallback(t, provider) })
	}
}

func verifyClaimedChannelFallback(t *testing.T, provider string) {
	t.Helper()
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
		send := func(_ context.Context, _ home.Root, _ delivery.PasteTarget, text string) channel.SendResult {
			sends++
			if text != "exact frame" {
				t.Fatalf("channel changed the frame: %q", text)
			}
			return channel.SendResult{Outcome: tc.channel}
		}
		other := func(context.Context, home.Root, delivery.PasteTarget, string) channel.SendResult {
			t.Fatal("a different provider received the selected channel's frame")
			return channel.SendResult{}
		}
		host := liveTalkHost{
			claudeSend: other, codexSend: other,
			deliver: func(context.Context, home.Root, delivery.PasteTarget, ports.DeliveryInput) (talkPaste, error) {
				pastes++
				return talkPaste{Outcome: ports.DeliveryDelivered}, nil
			},
		}
		if provider == "claude" {
			host.claudeSend = send
		} else {
			host.codexSend = send
		}
		thread := "60000000-0000-4000-8000-000000000001"
		target := delivery.PasteTarget{Binding: &core.Binding{Session: core.BindingSessionState{ProviderSessionID: &thread}}}
		got, handled, err := host.sendNowTmuxChannel(t.Context(), home.Root{}, target, provider, "exact frame")
		if !handled {
			got, err = host.deliverOutcome(t.Context(), home.Root{}, target, ports.DeliveryInput{Text: "exact frame"})
		}
		if got != tc.result || sends != 1 || pastes != tc.paste || errors.Is(err, delivery.ErrChannelEvidence) != tc.denied {
			t.Errorf("channel %v: got %v, %v; sends=%d pastes=%d", tc.channel, got, err, sends, pastes)
		}
	}
}
