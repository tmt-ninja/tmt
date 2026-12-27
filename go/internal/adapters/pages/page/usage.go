package page

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

const gzipLimit = 5_000_000

type Usage struct {
	Updates            int    `json:"updates"`
	UpdateLimit        int    `json:"updateLimit"`
	TailBytes          int    `json:"tailBytes"`
	TailBytesLimit     int    `json:"tailBytesLimit"`
	CheckpointBytes    int    `json:"checkpointBytes"`
	OtherDeviceUpdates int    `json:"otherDeviceUpdates"`
	StateBytes         int    `json:"stateBytes"`
	GzipBytes          int    `json:"gzipBytes,omitempty"`
	GzipLimit          int    `json:"gzipLimit"`
	Percent            int    `json:"percent"`
	Limiting           string `json:"limiting"`
}

func (v *View) tally(local string) Usage {
	u := Usage{UpdateLimit: 200, TailBytesLimit: 4 << 20, GzipLimit: gzipLimit, Limiting: "changes"}
	for id, stream := range v.streams {
		for ns, updates := range stream {
			if _, ok := v.snapshot.Streams[id].Checkpoints[ns]; ok {
				u.CheckpointBytes += len(updates[0])
				updates = updates[1:]
			}
			for _, update := range updates {
				u.Updates++
				u.TailBytes += len(update)
				if id != local {
					u.OtherDeviceUpdates++
				}
			}
		}
	}
	u.StateBytes = len(v.batch.Baseline) + u.CheckpointBytes + u.TailBytes
	return u
}

func (v *View) Usage(local string) (Usage, error) {
	u := v.tally(local)
	stored := u.StateBytes
	if stored >= 256<<10 {
		var err error
		u.GzipBytes, err = v.compressed(nil, 0)
		if err != nil {
			return Usage{}, err
		}
		stored = u.GzipBytes
	}
	u.Percent = u.Updates * 100 / u.UpdateLimit
	if percent := u.TailBytes * 100 / u.TailBytesLimit; percent > u.Percent {
		u.Percent, u.Limiting = percent, "recent-data"
	}
	if percent := stored * 100 / u.GzipLimit; percent > u.Percent {
		u.Percent, u.Limiting = percent, "stored-size"
	}
	return u, nil
}

// CompactPage reports each committed pair from the verified post-write
// snapshot. Later streams can fail independently of an earlier commit.
func (o *Owner) CompactPage(ctx context.Context, v *View, w Writer, notify func(colabstore.Envelope)) (Object, error) {
	a := v.snapshot.Authority
	if !a.Policy.Writable() || v.snapshot.Frozen {
		return nil, colabstore.ErrDenied
	}
	before, err := v.Usage(w.ID)
	if err != nil {
		return nil, err
	}
	report := Object{"pageId": a.Page, "by": w.ID, "before": before, "through": 0}
	var folded, left []Object
	for _, id := range slices.Sorted(maps.Keys(v.streams)) {
		if st := v.snapshot.Streams[id]; st != nil && len(st.Updates) > 0 && (!v.ownerDevice(id) || v.snapshot.Revoked[id]) {
			left = append(left, Object{"stream": id, "why": "not-owner-device"})
		}
	}
	merged := 0
	v, err = o.CombineTails(ctx, v, w, v.combinable(w), func(id string, count int, after *View) {
		merged += count
		through := after.snapshot.Streams[id].Last
		if id == w.ID {
			report["through"] = through
		} else {
			folded = append(folded, Object{"stream": id, "through": through, "mergedObjects": count})
		}
		if notify != nil {
			for _, cp := range after.Cut(id) {
				notify(cp)
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if len(left) > 0 {
		report["left"] = left
	}
	if len(folded) > 0 {
		report["folded"] = folded
	}
	if merged == 0 {
		report["skipped"] = "nothing-to-combine"
	}
	report["compacted"], report["mergedObjects"] = merged > 0, merged
	hash := sha256.Sum256([]byte(str(v.Content["html"])))
	report["sourceSha256"] = hex.EncodeToString(hash[:])
	report["after"], err = v.Usage(w.ID)
	return report, err
}
