//go:build trial

package flavor

// Trial reports the trial build of the native-compatible flavor (#6938).
// Ben runs that build against his native root before merge. Storage then
// accepts only the exact native schema, never migrates, and takes an online
// backup before the first write. Build it with -tags nativecompat,trial; the
// merged replacement is built without trial.
const Trial = true
