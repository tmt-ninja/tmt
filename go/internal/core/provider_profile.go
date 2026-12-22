package core

import "strings"

// ValidProviderProfileName reports whether name can be one directory below the
// isolated provider profiles.
func ValidProviderProfileName(name string) bool {
	if name == "" || len(name) > 64 || strings.ContainsRune("._-", rune(name[0])) {
		return false
	}
	return !strings.ContainsFunc(name, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune("._-", c))
	})
}

// Profile is the isolated profile this identity's next launch stays in, ""
// for none. A launch whose session was never confirmed still counts, so a
// seat cannot leave its profile because a preset was not associated.
func (s ResumeSnapshot) Profile() string {
	if s.ReplayPreset != nil {
		return s.ReplayPreset.Profile
	}
	if s.LaunchPreset != nil {
		return s.LaunchPreset.Profile
	}
	return ""
}
