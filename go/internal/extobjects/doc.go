// Package extobjects is the generic wire of the extension object channel:
// canonical identifiers, fixed-width binary values, the protocol bounds, the
// strict JSON admission every frame passes, and the typed request, result,
// admission callback, origin lifecycle and v3 sync frames. It names no Remote
// or Colab type and grants no authority: an identifier or digest proves nothing
// about who may use it. It ports the native tmt-extension-objects crate; the
// carrier that moves these frames over a channel is package carrier.
package extobjects
