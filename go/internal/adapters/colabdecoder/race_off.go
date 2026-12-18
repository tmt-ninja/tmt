//go:build !race

package colabdecoder

const raceBuild = false

// RaceScale leaves every budget as written; see race_on.go.
const RaceScale = 1
