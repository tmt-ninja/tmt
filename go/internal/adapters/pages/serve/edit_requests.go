package serve

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// editRequestBatch is the most requests one call settles, as in Rust.
const editRequestBatch = 16

type editRequest struct {
	writer, operation string
	base, source      string
	hunks             []saveHunk
}

// applyEditRequests settles the page's undecided version 1 edit requests,
// as Rust's apply_edit_requests does. A hosted editor link cannot seal page
// text, so it leaves an `edit-request` in its own stream and the owner
// saves it as the root-local writer. Each request is decided once
// (applied, conflict or refused) and the decision is kept, so a restart
// never applies one twice. A link that may no longer edit is refused.
// Version 2 metadata requests are settled by settleMetadata.
func (s *Server) applyEditRequests(ctx context.Context, sc scope) {
	epoch, ok := colabmodel.Decimal(sc.Epoch, false)
	if !ok || !s.admit() {
		return
	}
	defer s.admitted.Done()
	s.writer.Lock()
	defer s.writer.Unlock()
	defer s.pause(sc.Page)()
	if changed, err := s.owner.FreshKey(ctx, sc.Page); err != nil || changed {
		return
	}
	snap, err := s.owner.Store.Snapshot(ctx, s.owner.Key, sc.Page)
	if err != nil || snap.Authority.Policy.Epoch != epoch {
		return
	}
	decided, err := s.owner.Store.EditDecisions(ctx, sc.Page, epoch)
	if err != nil {
		return
	}
	v, err := s.owner.Read(ctx, sc.Page)
	if err != nil {
		return
	}
	var pending []editRequest
	var metadata []metadataRequest
	owners := ownerDevices(snap)
	for writer, own := range v.Own {
		intents, _ := own["intents"].(object)
		for key, raw := range intents {
			record, _ := raw.(object)
			if record["kind"] != "edit-request" {
				continue
			}
			version, _ := json.Marshal(record["version"])
			// A metadata request stays due until the owner's result is
			// published, even once decided.
			if string(version) == "2" {
				if !resultPublished(v, owners, outcomeKey(writer, key)) {
					metadata = append(metadata, metadataRequest{writer, key, record})
				}
				continue
			}
			if string(version) != "1" || decided[[2]string{writer, key}] {
				continue
			}
			r := editRequest{writer: writer, operation: key}
			r.base, _ = record["baseSha256"].(string)
			r.source, _ = record["source"].(string)
			if list, found := record["hunks"]; found {
				raw, err := json.Marshal(list)
				if err != nil || json.Unmarshal(raw, &r.hunks) != nil {
					continue
				}
			}
			pending = append(pending, r)
		}
	}
	slices.SortFunc(pending, func(a, b editRequest) int {
		if a.writer != b.writer {
			if a.writer < b.writer {
				return -1
			}
			return 1
		}
		if a.operation < b.operation {
			return -1
		}
		if a.operation > b.operation {
			return 1
		}
		return 0
	})
	if len(pending) > editRequestBatch {
		pending = pending[:editRequestBatch]
	}
	slices.SortFunc(metadata, func(a, b metadataRequest) int {
		return strings.Compare(a.writer+"/"+a.operation, b.writer+"/"+b.operation)
	})
	for i, r := range metadata {
		if i == editRequestBatch {
			break
		}
		if s.settleMetadata(ctx, sc, snap, v, epoch, r) {
			if v, err = s.owner.Read(ctx, sc.Page); err != nil {
				return
			}
		}
	}
	for _, r := range pending {
		state := s.settleEditRequest(ctx, sc, snap, v, r)
		if state == "" {
			continue
		}
		if s.owner.Store.DecideEdit(ctx, sc.Page, epoch, r.writer, r.operation, state) != nil {
			return
		}
		if state == "applied" {
			if v, err = s.owner.Read(ctx, sc.Page); err != nil {
				return
			}
		}
	}
}

// settleEditRequest decides one request; "" leaves it for a later try.
func (s *Server) settleEditRequest(ctx context.Context, sc scope, snap *colabstore.PageSnapshot, v *page.View, r editRequest) string {
	now := readerNow()
	if _, err := snap.Authority.Writer(snap.Devices[r.writer], r.writer, "content", snap.Authority.Head.Revision, &now); err != nil {
		return "refused"
	}
	current, ok := v.Content["html"].(string)
	if !ok {
		return "refused"
	}
	source := r.source
	if digest([]byte(current)) != r.base {
		if len(r.hunks) == 0 {
			return "conflict"
		}
		next, conflicts := mergeHunks(current, r.hunks)
		if len(conflicts) > 0 || len(next) > 2<<20 {
			return "conflict"
		}
		source = next
	}
	pub, err := s.owner.PrepareContent(ctx, v, s.local, r.operation, colabdecoder.ContentEdit{Source: source})
	if err != nil {
		return "refused"
	}
	if pub == nil {
		return "applied"
	}
	s.hub.Lock()
	defer s.hub.Unlock()
	data, accepted, err := s.owner.Commit(ctx, pub)
	if err != nil {
		return ""
	}
	var out colabstore.Outcome
	if json.Unmarshal(data, &out) != nil {
		return ""
	}
	switch out.Status {
	case "committed":
		if accepted == colabstore.New {
			s.announce(ctx, pub)
		}
		return "applied"
	case "rejected":
		return "refused"
	}
	return ""
}
