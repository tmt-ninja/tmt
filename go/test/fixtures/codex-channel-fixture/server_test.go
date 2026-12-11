package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestChannelPeerAcceptsOneThreadAndReturnsAReceipt(t *testing.T) {
	t.Setenv("MOCK_CHANNEL_LOG", filepath.Join(t.TempDir(), "events"))
	t.Setenv("MOCK_RECEIPT", "")
	state := &fixtureState{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer socket.CloseNow()
		_ = state.connection(r.Context(), socket)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	socket, _, err := websocket.Dial(ctx, "ws"+server.URL[len("http"):], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	call := func(method string, params object) object {
		t.Helper()
		if err := wsjson.Write(ctx, socket, request{ID: json.RawMessage(`"exact-call"`), Method: method, Params: params}); err != nil {
			t.Fatal(err)
		}
		var reply object
		if err := wsjson.Read(ctx, socket, &reply); err != nil {
			t.Fatal(err)
		}
		result, ok := reply["result"].(object)
		if !ok || reply["id"] != "exact-call" {
			t.Fatalf("reply to %s = %+v", method, reply)
		}
		return result
	}
	cwd := t.TempDir()
	fresh := call("thread/start", object{"cwd": cwd})
	thread, _ := fresh["thread"].(object)
	id, _ := thread["id"].(string)
	if !core.ValidUUID(id) || fresh["cwd"] != cwd {
		t.Fatalf("thread/start = %+v", fresh)
	}
	result := call("thread/queue/add", object{"threadId": id, "clientUserMessageId": "correlation", "input": []object{{"text": "hello"}}})
	submission, _ := result["queuedSubmission"].(object)
	receipt, _ := submission["id"].(string)
	if !core.ValidUUID(receipt) || submission["clientUserMessageId"] != "correlation" {
		t.Fatalf("queued submission = %+v", result)
	}
}
