package colabmodel

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestColabManagementMatchesCommittedVectors(t *testing.T) {
	var v struct {
		Payload, Management, ProjectsPayload, ManagementProjects string
		ProjectManagePayload, ManagementProjectManage            string
	}
	readVector(t, "model-v1.json", &v)
	for _, row := range []struct{ op, frame, payload string }{
		{"page.history", v.Management, v.Payload},
		{"page.projects", v.ManagementProjects, v.ProjectsPayload},
		{"project.manage", v.ManagementProjectManage, v.ProjectManagePayload},
	} {
		t.Run(row.op, func(t *testing.T) {
			raw, payload := vectorHex(t, row.frame), vectorHex(t, row.payload)
			req, err := DecodeManagement(raw, payload)
			if err != nil || req.Operation != row.op {
				t.Fatalf("operation = %s, %v; want %s", req.Operation, err, row.op)
			}
			got, err := req.Encode()
			if err != nil || !bytes.Equal(got, raw) {
				t.Fatalf("frame = %x, %v; want %x", got, err, raw)
			}
			checkManagementFields(t, req, raw, payload)
			payload[0] ^= 1
			if _, err := DecodeManagement(raw, payload); err == nil {
				t.Fatal("accepted a substituted payload")
			}
		})
	}
}

// Each change is applied to the original independent frame from model-v1.
func checkManagementFields(t *testing.T, req ManagementRequest, raw, payload []byte) {
	t.Helper()
	if _, err := DecodeManagement(append(bytes.Clone(raw), 0), payload); err == nil {
		t.Fatal("accepted trailing field data")
	}
	reject := func(index int, value string) {
		t.Helper()
		fields, err := splitFields(raw, 11, 1024)
		if err != nil {
			t.Fatal(err)
		}
		fields[index] = []byte(value)
		changed, err := frame(fields...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeManagement(changed, payload); err == nil {
			t.Fatalf("accepted field %d = %q", index, value)
		}
	}
	if req.Operation == "page.history" {
		reject(1, "2")
		reject(4, "01")
		reject(6, "unknown")
		for _, op := range []string{"member.add", "member.role", "member.remove"} {
			reject(6, op)
		}
		reject(9, "01790860000000")
		reject(10, "1790860000000")
		return
	}
	page := "00000000-0000-4000-8000-000000000002"
	if req.Operation == "project.manage" {
		page = SpaceScopePage
	}
	if req.Page != page || req.ExpectedRevision != "" {
		t.Fatalf("project scope = %q revision %q, want %q and empty", req.Page, req.ExpectedRevision, page)
	}
	for _, revision := range []string{"1", "0", "01"} {
		reject(4, revision)
	}
	reject(6, "page.history")
}

func TestBaselineRequiresStrictEpochDescriptor(t *testing.T) {
	hash := binaryEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32))
	base := map[string]string{"pageId": "00000000-0000-4000-8000-000000000002", "epoch": "1", "membershipRevision": "2", "sourceDigest": hash, "baselineCommitment": hash, "objectEnvelopeHash": hash, "title": "Page"}
	encode := func() []byte {
		t.Helper()
		raw, err := json.Marshal(base)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	raw := encode()
	b, err := DecodeBaseline(raw)
	if err != nil || b.Validate() != nil {
		t.Fatalf("valid baseline refused: %v", err)
	}
	for name, value := range map[string]string{"epoch": "01", "membershipRevision": "0", "sourceDigest": binaryEncoding.EncodeToString(make([]byte, 31)), "pageId": "invalid"} {
		old := base[name]
		base[name] = value
		if _, err := DecodeBaseline(encode()); err == nil {
			t.Errorf("accepted invalid %s", name)
		}
		base[name] = old
	}
	for _, prefix := range []string{`{"extra":true,`, `{"title":"Page",`} {
		if _, err := DecodeBaseline(append([]byte(prefix), raw[1:]...)); err == nil {
			t.Errorf("accepted %s", prefix)
		}
	}
}

func TestManagementOperationsRespectPageAndRevisionScope(t *testing.T) {
	var v struct{ Management, Payload string }
	readVector(t, "model-v1.json", &v)
	req, err := DecodeManagement(vectorHex(t, v.Management), vectorHex(t, v.Payload))
	if err != nil {
		t.Fatal(err)
	}
	for op, space := range map[string]bool{"page.pin": false, "page.projects": false, "project.manage": true, "page.new": true, "template.default": true} {
		t.Run(op, func(t *testing.T) {
			if validStatementOperation(op) {
				t.Fatal("management action admitted to log")
			}
			if _, err := DecodeStatementPayload(op, []byte("{}")); err == nil {
				t.Fatal("accepted statement payload")
			}
			for _, page := range []string{SpaceScopePage, req.Page} {
				for _, revision := range []string{"", "1"} {
					r := req
					r.Operation, r.Page, r.ExpectedRevision = op, page, revision
					want := (page == SpaceScopePage) == space && revision == ""
					if _, err := r.Encode(); (err == nil) != want {
						t.Errorf("page %s revision %q want accepted %t: %v", page, revision, want, err)
					}
				}
			}
		})
	}
	for _, op := range []string{"page.labels", "page.scripts", "member.add", "member.role", "member.remove"} {
		r := req
		r.Operation = op
		if _, err := r.Encode(); err == nil {
			t.Errorf("accepted %s", op)
		}
	}
	req.ExpiresAt++
	if _, err := req.Encode(); err == nil {
		t.Error("accepted lifetime beyond ten minutes")
	}
	req.ExpiresAt = 9_007_199_254_740_992
	req.IssuedAt = req.ExpiresAt - 1
	if _, err := req.Encode(); err == nil {
		t.Error("accepted timestamp outside exact integer range")
	}
}
