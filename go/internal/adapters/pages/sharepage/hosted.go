package sharepage

import (
	"encoding/json"
	"maps"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// HostedLimit bounds the content admitted by both ends of a hosted share.
const HostedLimit = 4 << 20

// HostedBytes counts a publication before any bytes are sent. A descriptor
// is only known after upload, so every file gets the same allowance.
func HostedBytes(meta, blocks map[string]any, files int) (int, error) {
	if files < 0 || files > colabmodel.DocumentAttachments {
		return 0, ErrInvalid
	}
	meta = maps.Clone(meta)
	delete(meta, "attachments")
	raw, err := json.Marshal(meta)
	if err != nil {
		return 0, err
	}
	n := len(raw) + files*colabmodel.AttachmentDescriptorBytes
	for id, b := range blocks {
		value, err := json.Marshal(b)
		if err != nil {
			return 0, err
		}
		n += HostedBlockBytes(id, value)
	}
	return n + HostedBraces(len(blocks)), nil
}

// HostedBlockBytes counts a UUID key, colon, value and trailing comma.
func HostedBlockBytes(id string, value []byte) int { return len(id) + len(value) + 4 }

// HostedBraces accounts for both braces and the absent last comma.
func HostedBraces(blocks int) int {
	if blocks == 0 {
		return 2
	}
	return 1
}
