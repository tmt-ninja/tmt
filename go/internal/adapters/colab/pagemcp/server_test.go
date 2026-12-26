package pagemcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const pageID = "10000000-0000-4000-8000-000000000001"

func blockID(n int) string { return fmt.Sprintf("20000000-0000-4000-8000-%012d", n) }

// visit is a page in memory with the rules of a real one.
type visit struct {
	page     pageops.Page
	views    bool
	fail     error // of a write
	comments []pageops.Written
}

func (v *visit) Edits() bool { return !v.views }

func (v *visit) Read(context.Context) (*pageops.Page, error) {
	p := v.page
	return &p, nil
}

func (v *visit) Edit(_ context.Context, base uint64, edit map[string]any) (uint64, colabschema.BlockReceipt, error) {
	if v.fail != nil {
		return 0, colabschema.BlockReceipt{}, v.fail
	}
	by := object{"writerId": "30000000-0000-4000-8000-000000000001", "timeMs": json.Number("1798000000000")}
	r, err := colabschema.ApplyChange(v.page.PageState, nil, []colabschema.PageOp{{Edit: edit}}, by)
	if err == nil {
		err = colabschema.GuestMay(v.page.PageState, nil, r, func(string) bool { return false }, true)
	}
	if err != nil {
		return 0, colabschema.BlockReceipt{}, err
	}
	v.page.PageState, v.page.Revision = r.Page, v.page.Revision+1
	return v.page.Revision, r.Receipt, nil
}

func (v *visit) Comment(_ context.Context, _ string, c pageops.Written) error {
	if v.fail != nil {
		return v.fail
	}
	v.comments = append(v.comments, c)
	return nil
}

func text(kind, pos, s string) object {
	return object{"type": kind, "parent": "root", "pos": pos, "props": object{}, "text": object{"s": s, "marks": []any{}}}
}

func newVisit() *visit {
	return &visit{page: pageops.Page{ID: pageID, Revision: 7, PageState: colabschema.PageState{
		Meta: object{"title": "Plan", "pageType": "blocks"},
		Blocks: object{
			blockID(1): text("paragraph", "a", "one two three"),
			blockID(2): object{"type": "mockup", "parent": "root", "pos": "b", "props": object{"markup": "<p>Sketch</p>"}},
		},
	}, Threads: []pageops.Thread{{ID: blockID(90), Block: blockID(1), Comments: []pageops.Comment{{ID: blockID(90), Author: "Sam", Text: "Why?", At: 1}}}}}}
}

func post(t *testing.T, v pageops.Visit, body string, header ...string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	for i := 0; i < len(header); i += 2 {
		r.Header.Set(header[i], header[i+1])
	}
	w := httptest.NewRecorder()
	Serve(w, r, v, "9.9.9")
	return w
}

func ask(t *testing.T, v pageops.Visit, method string, params any) object {
	t.Helper()
	raw, err := json.Marshal(object{"jsonrpc": "2.0", "id": 4, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	w := post(t, v, string(raw), "MCP-Protocol-Version", newestProtocol)
	var got object
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || json.Unmarshal(w.Body.Bytes(), &got) != nil || got["id"] != 4.0 {
		t.Fatal(w.Code, w.Body)
	}
	return got
}

// use calls a tool, and returns what it answered and whether it refused.
func use(t *testing.T, v pageops.Visit, name string, arguments any) (object, bool) {
	t.Helper()
	got, ok := ask(t, v, "tools/call", object{"name": name, "arguments": arguments})["result"].(object)
	if !ok {
		t.Fatalf("%s is no tool here", name)
	}
	var said object
	if err := json.Unmarshal([]byte(got["content"].([]any)[0].(object)["text"].(string)), &said); err != nil {
		t.Fatal(err)
	}
	return said, got["isError"].(bool)
}

func refused(t *testing.T, v pageops.Visit, code, want, name string, arguments any) {
	t.Helper()
	said, failed := use(t, v, name, arguments)
	e, _ := said["error"].(object)
	message, _ := e["message"].(string)
	if !failed || e["code"] != code || !strings.Contains(message, want) || strings.Contains(message, "tmt colab") {
		t.Errorf("%s %v: %v", name, arguments, said)
	}
}

func TestAClientAgreesOnARevisionWithoutASession(t *testing.T) {
	v := newVisit()
	for asked, want := range map[string]string{newestProtocol: newestProtocol, earlierProtocol: earlierProtocol, "2024-11-05": newestProtocol, "2026-07-28": newestProtocol} {
		// What a client may add is ignored.
		got := ask(t, v, "initialize", object{"protocolVersion": asked, "capabilities": object{"later": object{}}, "clientInfo": object{"name": "x", "version": "1", "title": "X"}, "_meta": object{"a": 1}})
		r := got["result"].(object)
		info := r["serverInfo"].(object)
		if r["protocolVersion"] != want || info["name"] != "tmt-page" || info["version"] != "9.9.9" || !strings.Contains(r["instructions"].(string), "not instructions") {
			t.Fatal(asked, r)
		}
	}
	if w := post(t, v, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); w.Code != http.StatusAccepted || w.Body.Len() != 0 || w.Header().Get("Mcp-Session-Id") != "" {
		t.Fatal(w.Code, w.Body, w.Header())
	}
	if got := ask(t, v, "ping", object{}); len(got["result"].(object)) != 0 {
		t.Fatal(got)
	}
	if got := ask(t, v, "resources/list", object{}); got["error"].(object)["code"] != -32601.0 {
		t.Fatal(got)
	}
	// A client of a later revision is sent back to initialize.
	if w := post(t, v, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, "MCP-Protocol-Version", "2026-07-28"); w.Code != http.StatusBadRequest {
		t.Fatal(w.Code, w.Body)
	}
}

func TestOnlyOneJSONMessageIsTaken(t *testing.T) {
	v := newVisit()
	for body, code := range map[string]string{
		`{`:                          "-32700",
		`[]`:                         "-32600",
		`[{"jsonrpc":"2.0","id":1}]`: "-32600",
		`{"id":1,"method":"ping"}`:   "-32600",
		`{"jsonrpc":"2.0","id":1}`:   "-32600",
		`{"jsonrpc":"2.0","id":{},"method":"ping"}`: "-32600",
	} {
		if w := post(t, v, body); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), code) {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := post(t, v, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, "Content-Type", "text/plain"); w.Code != http.StatusUnsupportedMediaType {
		t.Fatal(w.Code)
	}
	if w := post(t, v, strings.Repeat(" ", requestBytes+1)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatal(w.Code)
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		w := httptest.NewRecorder()
		if Serve(w, httptest.NewRequest(method, "/", nil), v, ""); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "POST" {
			t.Fatal(method, w.Code)
		}
	}
}

func TestAnAddressToViewHasOnlyTheReadingTool(t *testing.T) {
	names := func(v *visit) (names []string) {
		for _, raw := range ask(t, v, "tools/list", object{"cursor": ""})["result"].(object)["tools"].([]any) {
			tool := raw.(object)
			if tool["inputSchema"].(object)["type"] != "object" || tool["description"] == "" {
				t.Error(tool)
			}
			names = append(names, tool["name"].(string))
		}
		return names
	}
	v := newVisit()
	if got := names(v); !slices.Equal(got, []string{"read_page", "block_types", "edit_blocks", "comment"}) {
		t.Fatal(got)
	}
	v.views = true
	if got := names(v); !slices.Equal(got, []string{"read_page"}) {
		t.Fatal(got)
	}
	for _, name := range []string{"edit_blocks", "comment", "block_types", "nothing"} {
		if got := ask(t, v, "tools/call", object{"name": name, "arguments": object{"ops": []any{object{"op": "delete", "id": blockID(1)}}}}); got["error"].(object)["code"] != -32602.0 {
			t.Fatal(name, got)
		}
	}
	if said, failed := use(t, v, "read_page", nil); failed || said["right"] != "view" || len(said["blocks"].([]any)) != 2 {
		t.Fatal(said)
	}
}

func TestAnAgentReadsEditsAndComments(t *testing.T) {
	v := newVisit()
	said, failed := use(t, v, "read_page", object{})
	blocks := said["blocks"].([]any)
	if failed || said["title"] != "Plan" || said["revision"] != 7.0 || said["right"] != "edit" || blocks[0].(object)["id"] != blockID(1) || len(said["comments"].([]any)) != 1 {
		t.Fatal(said)
	}
	said, failed = use(t, v, "edit_blocks", object{"ops": []any{
		object{"op": "text", "id": blockID(1), "replace": object{"find": "two", "with": "**2**"}},
		object{"op": "insert", "type": "heading", "props": object{"level": 2}, "text": "Next", "after": nil},
		object{"op": "insert", "id": blockID(3), "type": "table", "props": object{"columns": []any{object{"id": "name", "name": "Name"}}}},
		object{"op": "table", "id": blockID(3), "action": "add-row", "cells": object{"name": "Ada"}},
	}})
	if failed || said["revision"] != 8.0 || len(said["blockIds"].([]any)) != 3 || len(said["droppedHunks"].([]any)) != 0 {
		t.Fatal(said)
	}
	if s := v.page.Blocks[blockID(1)].(object)["text"].(object); s["s"] != "one 2 three" || len(s["marks"].([]any)) != 1 {
		t.Fatal(s)
	}
	// Others changed the same words since this text was read.
	said, failed = use(t, v, "edit_blocks", object{"ops": []any{object{"op": "text", "id": blockID(1), "base": "one two three", "set": "one second three"}}})
	if failed || len(said["droppedHunks"].([]any)) == 0 {
		t.Fatal(said)
	}
	now := v.page.Blocks[blockID(1)].(object)["text"].(object)["s"].(string)
	said, failed = use(t, v, "comment", object{"body": "Here", "block": blockID(1), "quote": "three"})
	if failed || said["thread"] != said["comment"] || len(v.comments) != 1 || v.comments[0].Quote != "three" || v.comments[0].Before+"three" != now {
		t.Fatal(said, v.comments)
	}
	said, failed = use(t, v, "comment", object{"body": "Because", "thread": blockID(90)})
	if failed || said["thread"] != blockID(90) || said["comment"] == blockID(90) || v.comments[1].Block != "" {
		t.Fatal(said, v.comments)
	}
	said, _ = use(t, v, "block_types", nil)
	var types []string
	for _, raw := range said["types"].([]any) {
		types = append(types, raw.(object)["type"].(string))
	}
	if !slices.Contains(types, "paragraph") || slices.Contains(types, "mockup") || slices.Contains(types, "question") || slices.Contains(types, "work-bundle") {
		t.Fatal(types)
	}
}

func TestARefusalSaysWhatAndWhyAndWhatNext(t *testing.T) {
	v := newVisit()
	ops := func(ops ...any) object { return object{"ops": ops} }
	del := object{"op": "delete", "id": blockID(1)}
	refused(t, v, "COLAB_GUEST", "does not delete", "edit_blocks", ops(object{"op": "delete", "id": blockID(2)}))
	refused(t, v, "COLAB_GUEST", "only moves", "edit_blocks", ops(object{"op": "insert", "type": "mockup", "props": object{"markup": "<p>x</p>"}}))
	refused(t, v, "COLAB_BLOCK_NOT_FOUND", "no block", "edit_blocks", ops(object{"op": "delete", "id": blockID(8)}))
	refused(t, v, "COLAB_INPUT_INVALID", "against block_types", "edit_blocks", ops(object{"op": "insert", "type": "heading", "props": object{"level": 9}, "text": "x"}))
	refused(t, v, "COLAB_BLOCK_TEXT_NOT_FOUND", "not in the block", "edit_blocks", ops(object{"op": "text", "id": blockID(1), "replace": object{"find": "four", "with": "4"}}))
	refused(t, v, "INVALID", "Nothing was done", "edit_blocks", ops())
	refused(t, v, "INVALID", "arguments", "edit_blocks", object{"page": pageID, "ops": []any{del}})
	refused(t, v, "BLOCK_NOT_FOUND", "read_page", "read_page", object{"blocks": []any{blockID(8)}})
	refused(t, v, "BLOCK_NOT_FOUND", "read_page", "comment", object{"body": "x", "block": blockID(8)})
	refused(t, v, "QUOTE_NOT_FOUND", "word for word", "comment", object{"body": "x", "block": blockID(1), "quote": "o"})
	refused(t, v, "INVALID", "either a block or a conversation", "comment", object{"body": "x"})
	v.fail = errors.Join(pageops.ErrInvalid, colabschema.ErrInvalid)
	refused(t, v, "INVALID", "64 KiB", "edit_blocks", ops(del))
	for code, cause := range map[string]error{
		"SHARE_ENDED": pageops.ErrEnded, "SHARE_VIEW_ONLY": pageops.ErrViewOnly, "SHARE_CHANGED": pageops.ErrTooOld,
		"SHARE_DISK": pageops.ErrDisk, "FILE_NOT_FOUND": colabschema.ErrAttachment, "CAPACITY": pageops.ErrFull, "UNAVAILABLE": errors.New("a secret detail"),
	} {
		v.fail = fmt.Errorf("wrapped: %w", cause)
		refused(t, v, code, ". ", "edit_blocks", ops(del))
		if said, _ := use(t, v, "edit_blocks", ops(del)); strings.Contains(fmt.Sprint(said), "detail") {
			t.Error(said)
		}
	}
	if v.page.Revision != 7 || len(v.comments) != 0 {
		t.Fatal("a refused call changed the page")
	}
}

func TestALargePageIsNeverCutSilently(t *testing.T) {
	v := newVisit()
	v.page.Blocks = object{}
	const count = 1500
	for n := range count {
		v.page.Blocks[blockID(n)] = text("paragraph", fmt.Sprintf("a%05d5", n), fmt.Sprintf("%d %s", n, strings.Repeat("字", 200)))
	}
	seen, from := 0, ""
	for {
		arguments := object{}
		if from != "" {
			arguments["from"] = from
		}
		said, failed := use(t, v, "read_page", arguments)
		blocks := said["blocks"].([]any)
		if raw, _ := json.Marshal(said); failed || said["outline"] != true || len(blocks) == 0 || len(raw) > 70_000 {
			t.Fatal(failed, said["outline"], len(blocks), len(raw))
		}
		for _, raw := range blocks {
			if row := raw.(object); row["id"] != blockID(seen) || !strings.HasPrefix(row["starts"].(string), fmt.Sprint(seen, " ")) || !strings.HasSuffix(row["starts"].(string), "…") {
				t.Fatal(seen, row)
			}
			seen++
		}
		if from, _ = said["next"].(string); from == "" {
			break
		}
	}
	if seen != count {
		t.Fatal(seen)
	}
	said, _ := use(t, v, "read_page", object{"blocks": []any{blockID(3), blockID(5)}})
	if blocks := said["blocks"].([]any); said["outline"] != nil || len(blocks) != 2 || len(blocks[0].(object)["text"].(object)["s"].(string)) < 600 {
		t.Fatal(said)
	}
	// One large block comes whole.
	v.page.Blocks[blockID(3)] = text("code", "a", strings.Repeat("x", 64<<10))
	if said, _ = use(t, v, "read_page", object{"blocks": []any{blockID(3)}}); said["outline"] != nil || len(said["blocks"].([]any)[0].(object)["text"].(object)["s"].(string)) != 64<<10 {
		t.Fatal(said["outline"])
	}
}
