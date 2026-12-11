package api

import (
	"encoding/json/jsontext"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestOpsKeptReplyDecoderMatchesNativeBounds(t *testing.T) {
	for _, tc := range []struct {
		operation string
		input     string
		ok        bool
	}{
		{opsKeptList, `{}`, true},
		{opsKeptList, `{"limit":64,"memberId":null,"before":{"atMs":9007199254740991,"key":"rsp_7"}}`, true},
		{opsKeptList, `{"limit":0}`, false},
		{opsKeptList, `{"limit":65}`, false},
		{opsKeptList, `{"memberId":"00000000-0000-0000-0000-000000000000"}`, false},
		{opsKeptList, `{"before":{"atMs":0,"key":"rsp_7"}}`, false},
		{opsKeptList, `{"before":{"atMs":9007199254740992,"key":"rsp_7"}}`, false},
		{opsKeptList, `{"before":{"atMs":1,"key":"rsp_7","extra":0}}`, false},
		{opsKeptShow, `{"key":"req_a062a0a1-b7c4-4f16-a2a2-aa3dd1410001"}`, true},
		{opsKeptShow, `{"key":"rsp_9007199254740991"}`, true},
		{opsKeptShow, `{"key":"rsp_9007199254740992"}`, false},
		{opsKeptShow, `{"key":"rsp_01"}`, false},
		{opsKeptShow, `{"key":"rsp_0"}`, false},
		{opsKeptRemove, `{"key":"rsp_7"}`, true},
		{opsKeptRemove, `{"key":"rsp_7","key":"rsp_8"}`, false},
		{opsKeptRemove, `{"key":"rsp_7","identityId":"other"}`, false},
	} {
		t.Run(tc.operation+"/"+tc.input, func(t *testing.T) {
			_, ok := decodeOpsKept(tc.operation, jsontext.Value(tc.input))
			if ok != tc.ok {
				t.Fatalf("input accepted = %t, want %t", ok, tc.ok)
			}
		})
	}
}

func TestOpsKeptChecksInputAndConfigBeforeOpeningStorage(t *testing.T) {
	root := filepath.Join(t.TempDir(), "uncreated")
	calls := 0
	s := requestSession{root: home.Root{Dir: root}, resolveUserName: func() (string, error) {
		calls++
		return "", errors.New("invalid fixture settings")
	}}
	for _, tc := range []struct {
		input, code string
		calls       int
	}{
		{`{"key":"rsp_0"}`, "API_INPUT_INVALID", 0},
		{`{"key":"rsp_1"}`, "CONFIG_ERROR", 1},
	} {
		_, fault := s.respondOpsKept(t.Context(), Request{Operation: opsKeptShow, Input: jsontext.Value(tc.input)})
		if fault == nil || fault.Code != tc.code || calls != tc.calls {
			t.Fatalf("response = %+v, config calls = %d", fault, calls)
		}
	}
	if _, err := os.Lstat(root); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("kept replies opened storage first: %v", err)
	}
}
