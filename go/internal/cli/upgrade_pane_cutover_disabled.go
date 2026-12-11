//go:build (!darwin && !linux) || !nativecompat || trial

package cli

import "context"

func (application) upgradePaneRenameHints(context.Context) []string { return nil }
