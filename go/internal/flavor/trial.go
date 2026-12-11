//go:build trial

package flavor

// Trial reports the trial build of the native-compatible flavor (#6938).
// Storage then accepts only the exact native schema, never migrates, and
// takes an online backup before the first write. Build it with -tags
// nativecompat,trial; the shipped tmt is built without trial.
const Trial = true
