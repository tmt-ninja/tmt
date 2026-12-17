package cli

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// Native UpgradeFailure::code (native_install/upgrade.rs :61-88) names the
// schema value first, then a missing PR credential, an unsupported installer
// and an unavailable PR channel. Only NATIVE_UPGRADE_FAILED carries a cause.
func TestUpgradeFailureCodesMatchNative(t *testing.T) {
	for _, test := range []struct {
		err  error
		code string
	}{
		{release.ErrNativeSchemaUnknown, "NATIVE_SCHEMA_UNKNOWN"},
		{release.ErrNativeSchemaAhead, "NATIVE_SCHEMA_AHEAD"},
		{fmt.Errorf("wrapped: %w", release.ErrNativeSchemaDowngrade), "NATIVE_SCHEMA_DOWNGRADE"},
		{release.ErrNativePRAuthRequired, "NATIVE_PR_AUTH_REQUIRED"},
		{install.ErrNativeHandoffUnsupported, "NATIVE_UPGRADE_INSTALLER_UNSUPPORTED"},
		{release.ErrNativePRChannelUnavailable, "NATIVE_PR_CHANNEL_UNAVAILABLE"},
		{errors.New("other"), "NATIVE_UPGRADE_FAILED"},
	} {
		failure := failedUpgrade(test.err).failure
		if failure.Code != test.code || failure.Message != test.err.Error() ||
			(failure.Cause != "") != (test.code == "NATIVE_UPGRADE_FAILED") {
			t.Fatalf("%v: failure = %+v, want %s", test.err, failure, test.code)
		}
	}
}
