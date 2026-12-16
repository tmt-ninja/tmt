package colabcmd

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
)

func TestDesignBundleAndPublishedVector(t *testing.T) {
	for _, file := range []string{"design/systems/tmt-gui/generated/bundle.json", "extensions/tmt-colab/contracts/vectors/design-release-bundle-v1.json"} {
		raw, err := os.ReadFile("../../../" + file)
		if err != nil {
			t.Fatal(err)
		}
		var b struct{ Version, Hash, System, Name string }
		if err := json.Unmarshal(raw, &b); err != nil {
			t.Fatal(err)
		}
		if got := designHash(raw); got != b.Hash {
			t.Fatal(file, got, b.Hash)
		}
		c, run := testLocalCommand(t)
		c.app = fstest.MapFS{"design.json": {Data: raw}}
		list := run("design", "ls")
		rows := list["systems"].([]any)
		if list["spaceId"] != nil || len(rows) != 1 || rows[0].(object)["latest"] != b.Version {
			t.Fatal(list)
		}
		show := run("design", "show", strings.ToUpper(b.Name)+"@"+b.Version)
		if show["lock"] != b.System+"@"+b.Version+"#"+b.Hash || show["pin"] != b.System || len(show["components"].([]any)) == 0 {
			t.Fatal(show["lock"])
		}
		r := designRelease{Version: b.Version, Bundle: b.Hash}
		if err := c.printDesign(nil, b.System, r, bytes.Replace(raw, []byte(b.Name), []byte("edited"), 1)); !errors.Is(err, errDesignInvalid) {
			t.Fatal(err)
		}
	}
}

func TestDesignHashPreservesOrderAndCanonicalNumbers(t *testing.T) {
	for _, n := range []string{"1.0", "1e3", "1e21", "12345678901234567890"} {
		if designHash([]byte(`{"n":`+n+`}`)) != "" {
			t.Fatal(n)
		}
	}
	left := designHash([]byte(`{"n":0,"text":"hash","object":{"hash":1}}`))
	if left == "" || left != designHash([]byte(`{"hash":"excluded","n":-0,"text":"hash","object":{"hash":1}}`)) {
		t.Fatal(left)
	}
	for _, other := range []string{`{"text":"hash","n":0,"object":{"hash":1}}`, `{"n":0,"text":"hash","object":{"hash":2}}`} {
		if left == designHash([]byte(other)) {
			t.Fatal(other)
		}
	}
}

func TestDesignLocalRootAndRelease(t *testing.T) {
	c, run := testLocalCommand(t)
	gui, err := os.ReadFile("../../../design/systems/tmt-gui/generated/bundle.json")
	if err != nil {
		t.Fatal(err)
	}
	c.app = fstest.MapFS{"design.json": {Data: gui}}
	published, err := os.ReadFile("../../../extensions/tmt-colab/contracts/vectors/design-release-bundle-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var b struct{ Version, Hash string }
	if err := json.Unmarshal(published, &b); err != nil {
		t.Fatal(err)
	}
	attachment := newID()
	config, _ := json.Marshal(object{"name": "Studio", "prefix": "tmt-ui", "components": []any{object{"tag": "button"}}, "releases": []any{object{"version": "old"}, object{"version": b.Version, "bundle": b.Hash, "attachment": attachment}}})
	source := `<script type="application/json" data-tmt-ds="design-system">` + string(config) + "</script>"
	create := func(project string) string {
		c.stdin = strings.NewReader(source)
		return run("page", "create", "--title", "Design", "--project", project, "--file", "-", "--html", "--layout", "column", "--reason", "Design system", "--no-open")["pageId"].(string)
	}
	create("Other")
	id := create("tmt:design-system")
	list := run("design", "list")
	rows := list["systems"].([]any)
	if len(rows) != 2 || rows[0].(object)["builtIn"] != true || rows[1].(object)["system"] != id || rows[1].(object)["latest"] != b.Version || rows[1].(object)["components"] != float64(1) {
		t.Fatal(list)
	}
	for _, input := range []string{"tmt-ui@old", id[:8] + "@absent"} {
		if err := c.local(t.Context(), []string{"design", "show", input}); !errors.Is(err, errNoRelease) {
			t.Fatal(input, err)
		}
	}
	if err := c.local(t.Context(), []string{"design", "show", "unknown"}); err == nil || err.Error() != "COLAB_DESIGN_SYSTEM_NOT_FOUND" {
		t.Fatal(err)
	}
	path := filepath.Join(c.root, "colab", "door.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req serve.AttachReadRequest
		if r.URL.Path != serve.AttachReadPath || json.NewDecoder(r.Body).Decode(&req) != nil || req.Page != id || req.Attachment != attachment || req.Version != 1 {
			t.Error(req)
			w.WriteHeader(400)
			return
		}
		data, _ := json.Marshal(serve.AttachmentRead{Bytes: base64.RawURLEncoding.EncodeToString(published)})
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		if _, err := w.Write(data); err != nil {
			t.Error(err)
		}
	})}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	defer func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	}()
	for _, input := range []string{"tmt-ui", id[:8], "StUdIo@" + b.Version} {
		got := run("design", "show", input)
		if got["spaceId"] != list["spaceId"] || got["system"] != id || got["lock"] != id+"@"+b.Version+"#"+b.Hash || got["meta"] != `<meta name="tmt-ds" content="`+id+`">` {
			t.Fatal(input, got["lock"])
		}
		first := got["components"].([]any)[0].(object)
		if len(first) != 4 || first["tag"] != "acme-button" || first["props"].(object)["variant"] == nil {
			t.Fatal(first)
		}
	}
}
