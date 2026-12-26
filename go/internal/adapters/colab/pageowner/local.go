//go:build !wasm

package pageowner

// ForTests turns the page store on and gets everything that goes wrong in it.
// Only tests set it, and archtest holds that. An owner turns it on in the
// settings.
var ForTests func(error)
