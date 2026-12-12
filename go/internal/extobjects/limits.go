package extobjects

// Protocol bounds shared by every consumer of the wire.
const (
	// PrefixBytes is the big-endian length prefix before every frame body.
	PrefixBytes = 4
	// MinFrameBytes is the smallest JSON body: an empty object.
	MinFrameBytes = 2
	// FrameBytes is the largest JSON body, excluding its length prefix.
	FrameBytes = 65_536
	// JSONDepth is the deepest object/array nesting an admitted body may have.
	JSONDepth = 8
	// MaxSafeInteger is the largest value of a JSON numeric field. Counters are
	// decimal strings and are not bound by it.
	MaxSafeInteger = 1<<53 - 1
	// ChunkBytes is the largest decoded part or read chunk.
	ChunkBytes = 32_768
	// PolicyBytes is the largest decoded policy input.
	PolicyBytes = 2_048
	// PayloadBytes is the largest serialized opaque payload one object may hold.
	PayloadBytes = 12 * 1024 * 1024
	// BackendIDBytes is the longest backend identifier.
	BackendIDBytes = 32

	// V3FrameBytes is the v3 sync JSON body, excluding its prefix.
	V3FrameBytes = 397_312
	// SyncDocumentBytes is the canonical fields map of one sync document.
	SyncDocumentBytes = 393_216
	// SyncMetadataBytes is the encoded non-document metadata of one sync frame.
	SyncMetadataBytes = 4_096
	// SyncPageDocuments is the most documents in one query response.
	SyncPageDocuments = 256
	// SyncContinuationBytes bounds a discovery run continuation.
	SyncContinuationBytes = 1_024
	// SyncInterests is the page interests of one channel.
	SyncInterests = 3
	// InstallationSyncInterests is the page interests of one installation.
	InstallationSyncInterests = 12
	// SyncBindings is the generation-scoped bound contexts of one channel.
	SyncBindings = 8
)
