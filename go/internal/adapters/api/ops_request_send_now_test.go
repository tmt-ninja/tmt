package api

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestOpsSendNowChecksExactInputAndSettingsBeforeStorage(t *testing.T) {
	root := filepath.Join(t.TempDir(), "uncreated")
	settingsReads := 0
	s := requestSession{
		root: home.Root{Dir: root},
		dispatchDelivery: DispatchDelivery{Settings: func() (DispatchSettings, error) {
			settingsReads++
			return DispatchSettings{}, errors.New("fixture settings are malformed")
		}},
		sendNow: func(context.Context, *storage.Storage, core.IdentityID, core.RequestID, time.Duration) (SendNowResponse, error) {
			t.Fatal("send-now reached transport during invalid preflight")
			return SendNowResponse{}, nil
		},
	}
	for _, test := range []struct {
		input, code string
		reads       int
	}{
		{`{"requestId":"req_11111111"}`, "API_INPUT_INVALID", 0},
		{`{"requestId":"req_11111111-1111-4111-8111-111111111111","extra":true}`, "API_INPUT_INVALID", 0},
		{`{"requestId":"req_11111111-1111-4111-8111-111111111111"}`, "CONFIG_ERROR", 1},
	} {
		_, fault := s.respondOpsSendNow(t.Context(), Request{Input: jsontext.Value(test.input), Identity: new("Sender")})
		if fault == nil || fault.Code != test.code || settingsReads != test.reads {
			t.Fatalf("%s returned %+v after %d settings reads", test.input, fault, settingsReads)
		}
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("send-now opened storage during preflight: %v", err)
	}
}
