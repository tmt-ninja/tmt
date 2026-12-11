package colabmodel

import (
	"bytes"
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
			payload[0] ^= 1
			if _, err := DecodeManagement(raw, payload); err == nil {
				t.Fatal("accepted a substituted payload")
			}
		})
	}
}
