package cli

import (
	"io"
	"os"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// driverHintEligible is native skill_reminder.rs eligible_for_driver_hint
// (:93-95): a human command that works_with_hosts (:101-127), among those
// reaching main.rs:206. Each row names the native variant it stands for.
func driverHintEligible(inv invocation) bool {
	if inv.json || inv.help || inv.version || len(inv.path) == 0 {
		// mode.json (:94); Help and Version (:108-109).
		return false
	}
	if strings.HasPrefix(inv.path[0], "__native-") {
		// The Native* installation plumbing (:119-126).
		return false
	}
	switch inv.path[0] {
	case "extension":
		// The built-in 'extension ls', install, upgrade and rm are native
		// ExtensionInstall, and 'extension hooks' is ExtensionHooks
		// (parser.rs:693-699, :735-737); works_with_hosts excludes neither,
		// only the external Extension dispatch (:104). Install, upgrade and
		// rm return before root resolution and reach the hint through
		// presentPostamble.
		if len(inv.path) < 2 {
			return false
		}
		switch inv.path[1] {
		case "hooks":
			return true
		case "ls", "install", "upgrade", "rm":
			return len(inv.path) == 2
		}
		return false
	case "api", "mcp", "help", "version", "completion", "__completion-script", "__complete", "driver",
		"__flush", "__member-operation", takeOverCommand, "__clock", "__headless", "__hook", "__digest-hook", "__reply-notice-worker", "__request-observer":
		// Api and ApiSession, Mcp, Help, Version, Completion,
		// CompletionScript, Complete, Driver, HookFlush, ProviderHook,
		// DigestHook, ReplyNoticeWorker, RequestObserver (:104-118). Other
		// hidden commands are not in native's list.
		return false
	case "providers", "discover":
		// main.rs:127-131 and :136-138 return before the postamble.
		return false
	case "add":
		// GuardedBind returns early (main.rs:139-142).
		return !inv.has("expect")
	case "workspace":
		// workspace_snapshot_command.rs:18-27 (main.rs:132-135).
		if len(inv.path) > 1 {
			switch inv.path[1] {
			case "show", "restore", "save", "ls", "rm":
				return false
			}
		}
	}
	return true
}

// hintedDrivers are the shipped hosts a hint names, with the caller variables
// of a pane and of its server. A Rex pane ID is unique across servers.
var hintedDrivers = [...]struct{ name, title, pane, server string }{
	{"herdr", "Herdr", "HERDR_PANE_ID", "HERDR_SOCKET_PATH"},
	{"rex", "Rex", "REX_BLOCK", "REX_BLOCK"},
}

// driverHint is native skill_reminder.rs driver_hint (:146-160): the hint
// for a pane of a shipped host that no approved driver serves, and the place
// it is about (the pane on its server).
func driverHint(name, title, pane, server string, approved bool) (hint, place string, ok bool) {
	if pane == "" || server == "" || approved {
		return "", "", false
	}
	return title + " panes need the " + title + " driver: " + flavor.Binary + " driver install " + name, server + " " + pane, true
}

// presentDriverHint is native present_driver_hint (:162-187): after a
// command's own result, whatever its status, once a UTC day for each pane,
// unless hints are off. It reports whether a hint was shown.
func presentDriverHint(root home.Root, stderr io.Writer) bool {
	if strings.EqualFold(os.Getenv("TMT_HINTS"), "off") {
		return false
	}
	for _, driver := range hintedDrivers {
		pane, server := invoke.Getenv(driver.pane), invoke.Getenv(driver.server)
		if pane == "" || server == "" {
			continue
		}
		approved := slices.ContainsFunc(host.ReadExternalApprovals(root).CallerHosts(), func(approval host.CallerHost) bool {
			return approval.Name == driver.name
		})
		hint, place, ok := driverHint(driver.name, driver.title, pane, server, approved)
		if !ok {
			continue
		}
		day := uint64(wallClock{}.NowMs()) / 86_400_000
		if !runtime.HintDueToday(root.Dir, driver.name+"-driver", place, day) {
			continue
		}
		_ = clistyle.WriteHint(stderr, outputTerminal(stderr), hint)
		return true
	}
	return false
}
