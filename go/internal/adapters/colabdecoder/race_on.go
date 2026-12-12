//go:build race

package colabdecoder

// raceBuild: the race detector maps its shadow memory as private writable
// data, so an absolute data limit would end the instrumented child itself.
const raceBuild = true
