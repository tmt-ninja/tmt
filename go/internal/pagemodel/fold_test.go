package colabmodel

import "testing"

func TestColabFoldModelMatchesCommittedOracle(t *testing.T) {
	type envelopeVector struct{ Envelope, EnvelopeHash string }
	var v struct {
		SpaceID, OwnerKey string
		Keys              map[string]string
		Logs              map[string][]string
		Cases             []struct {
			Name, Log string
			Model     struct {
				Anchor string
				Listed *bool
			}
			Frames []struct {
				StreamID           string
				Anchor, Checkpoint *envelopeVector
			}
		}
	}
	readVector(t, "fold-v1.json", &v)
	if len(v.Cases) != 18 {
		t.Fatalf("fold corpus size = %d; want 18", len(v.Cases))
	}
	owner := [32]byte(attachmentVectorBytes(t, v.OwnerKey))
	unwrap := func(t *testing.T, raw string) *ObjectEnvelope {
		t.Helper()
		e, err := ParseObjectJSON(attachmentVectorBytes(t, raw))
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	const signer = "50000000-0000-4000-8000-000000000001"
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var head *StatementHead
			var revoke *StatementDeviceRevoke
			for _, raw := range v.Logs[c.Log] {
				stmt, err := ParseStatementJSON(attachmentVectorBytes(t, raw))
				if err != nil {
					t.Fatal(err)
				}
				next, err := stmt.VerifyNext(v.SpaceID, owner, head)
				if err != nil {
					t.Fatal(err)
				}
				head = &next.Head
				if r, ok := next.Payload.(StatementDeviceRevoke); ok && r.DeviceID == signer {
					revoke = &r
				}
			}
			if head == nil {
				t.Fatal("empty owner log in fixture")
			}
			count := 0
			for _, f := range c.Frames {
				if f.Checkpoint == nil {
					continue
				}
				count++
				fold := unwrap(t, f.Checkpoint.Envelope)
				header, err := fold.Header()
				if err != nil || header.Context.Kind != "fold" || header.CoveredDevice == nil ||
					*header.CoveredDevice != f.StreamID {
					t.Fatalf("fold header = %+v, %v", header, err)
				}
				result := "missing"
				for _, row := range c.Frames {
					if row.StreamID != f.StreamID || row.Anchor == nil {
						continue
					}
					key := [32]byte(attachmentVectorBytes(t, v.Keys[f.StreamID]))
					if err := CheckFoldAnchor(header, unwrap(t, row.Anchor.Envelope), key); err == nil {
						result = "ok"
					} else {
						result = "refused"
					}
					break
				}
				if result != c.Model.Anchor {
					t.Fatalf("anchor = %s; want %s", result, c.Model.Anchor)
				}
				if listed := c.Model.Listed; listed != nil {
					hash, err := fold.Hash()
					if err != nil || hash != [32]byte(attachmentVectorBytes(t, f.Checkpoint.EnvelopeHash)) {
						t.Fatalf("fold hash mismatch: %v", err)
					}
					if revoke == nil || revoke.ListsFold(hash) != *listed {
						t.Fatalf("fold revoke membership differs from the vector's %t", *listed)
					}
				}
			}
			if count == 0 {
				t.Fatal("fixture has no fold")
			}
		})
	}
}

// Generated with colab-client's stream-cut.input and bytes.frame, using
// Objects.cuts and Objects.revision field order for one content update.
func TestRevisionMatchesClientWithEmptyOwnCut(t *testing.T) {
	a := Authority{Space: "sssssssssssssssssssssssssssssssssssssssssss", Page: "60000000-0000-4000-8000-000000000001"}
	a.PageHead.Revision = 2
	a.Policy.Epoch = 1
	const stream = "60000000-0000-4000-8000-000000000002"
	var tail [32]byte
	for i := range tail {
		tail[i] = 1
	}
	got, err := a.Revision([]StreamCut{
		{StreamID: stream, Namespace: "content", CheckpointSeq: "0", TailHeadSeq: "1", TailHeadHash: tail},
		{StreamID: stream, Namespace: "own", CheckpointSeq: "0", TailHeadSeq: "0"},
	})
	if err != nil || got != "v1:3df91cf0ce216673bd9a6a309da80955d6620e3df3157fbb4b8fd340f7f2defb" {
		t.Fatalf("revision %s: %v", got, err)
	}
}
