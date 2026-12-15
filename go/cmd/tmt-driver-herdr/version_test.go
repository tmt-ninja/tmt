package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/herdr"
)

func TestDriverReportsEmbeddedVersion(t *testing.T) {
	version := strings.TrimSuffix(versionFile, "\n")
	if version == "" || versionFile != version+"\n" || strings.ContainsAny(version, " \r\n\t") {
		t.Fatalf("invalid driver VERSION %q", versionFile)
	}
	var out bytes.Buffer
	status := herdr.Serve([]string{"__tmt-driver", "1", "capabilities"}, strings.NewReader(""), &out, version)
	var response struct {
		OK struct{ Name, Version string }
	}
	if status != 0 || json.Unmarshal(out.Bytes(), &response) != nil || response.OK.Name != "herdr" || response.OK.Version != version {
		t.Fatalf("driver status %d, capabilities %s", status, out.String())
	}
}
