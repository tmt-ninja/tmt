//go:build !networkcolab

package remotecmd

// networkColab lets the owner's confirmed browser, and the guest of a hub, open
// Colab through the network entry. Released builds refuse it until its security review (#8762)
// has passed; the networkcolab tag exists for the tests and that review only.
const networkColab = false
