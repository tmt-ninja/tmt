//go:build !networkcolab

package colabcmd

// networkColab lets a serve become a hub. Released builds refuse it until its
// security review (#8764) has passed, as Remote does with the same tag.
const networkColab = false
