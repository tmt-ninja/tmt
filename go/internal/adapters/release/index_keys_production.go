//go:build !releaserehearsal

package release

// pinnedIndexKeys is what a shipped build trusts: the production key set and
// nothing else. index_keys_rehearsal.go declares it for the rehearsal tag, so
// exactly one declaration exists per build.
var pinnedIndexKeys = productionIndexKeys

// buildLabel marks refusals of a rehearsal build; a shipped build has none.
const buildLabel = ""

// VersionLabel follows the version in `--version`; a shipped build adds none.
const VersionLabel = ""
