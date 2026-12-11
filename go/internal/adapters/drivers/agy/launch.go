package agy

import (
	"slices"
	"strings"
)

// WithLaunchModel applies native AgyLifecycle::resume_settings to a selected model.
func WithLaunchModel(args []string, model string) []string {
	if model == "" {
		return args
	}
	prefix, tail := launchArgumentParts(args)
	result := make([]string, 0, len(args)+2)
	for i := 0; i < len(prefix); i++ {
		flag, _, inline := strings.Cut(prefix[i], "=")
		if flag == "--model" || flag == "-m" {
			if !inline && i+1 < len(prefix) {
				i++
			}
		} else {
			result = append(result, prefix[i])
		}
	}
	return append(append(result, "--model", model), tail...)
}

// WithWritableStateDirectory follows native AgyLifecycle::prepare_launch.
// Only the interactive command receives the Core state directory.
func WithWritableStateDirectory(args []string, directory string) []string {
	prefix, tail := launchArgumentParts(args)
scan:
	for i := 0; i < len(prefix); i++ {
		flag, value, inline := strings.Cut(prefix[i], "=")
		switch flag {
		case "--add-dir", "--agent", "--conversation", "-r", "--effort", "--input-format",
			"--json-schema", "--log-file", "--mode", "--model", "-m", "--output-format",
			"--print-timeout", "--project", "--settings":
			if !inline && i+1 < len(prefix) {
				i++
				value = prefix[i]
			}
			if flag == "--add-dir" && value == directory {
				return args
			}
		default:
			if strings.HasPrefix(prefix[i], "-") {
				continue
			}
			switch prefix[i] {
			case "acp", "agent", "agents", "changelog", "help", "install", "mcp", "mic-serve",
				"models", "plugin", "plugins", "remote-control", "update":
				return args
			}
			break scan
		}
	}
	return append(append(slices.Clone(prefix), "--add-dir", directory), tail...)
}

func launchArgumentParts(args []string) ([]string, []string) {
	if i := slices.Index(args, "--"); i >= 0 {
		return args[:i], args[i:]
	}
	return args, nil
}
