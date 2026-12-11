//go:build trial && !nativecompat

package flavor

// The trial build exists only to run against the native root, so it must be
// native-compatible. This undefined name fails any trial build without
// nativecompat.
var _ = trialBuildRequiresNativecompatTag
