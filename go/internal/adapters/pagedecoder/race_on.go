//go:build race

package colabdecoder

// raceBuild: the race detector maps its shadow memory as private writable
// data, so an absolute data limit would end the instrumented child itself.
const raceBuild = true

// RaceScale is the one factor for decoder work in race builds, which are
// never shipped: Deadline and the serve tests' fixture waits use it. There the
// decoder child is the race-instrumented test binary. In nightly go.yml run
// 50013725001 (Linux) decoder-bound tests ran 7-37x slower than without -race
// (TestContentBaselineAndEdit: 0.22 s -> 8.1 s) and serve tests, which start
// several children, 21-80x (eight-page subpage.createBatch: 0.36 s -> 29 s).
const RaceScale = 20
