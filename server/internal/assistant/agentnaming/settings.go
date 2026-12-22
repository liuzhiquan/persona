package agentnaming

import "github.com/nwverse/persona/server/internal/i18n"

const (
	MaxNamingChanges  = 1000
	MaxNamingInterval = 8760
)

// Limit returns the validated automatic naming cap in max, or the default of one.
func Limit(max *int) int {
	if max != nil && *max >= 1 && *max <= MaxNamingChanges {
		return *max
	}
	return 1
}

// Interval returns the validated refresh interval in hours, or zero when off.
func Interval(hours *int) int {
	if hours != nil && *hours >= 0 && *hours <= MaxNamingInterval {
		return *hours
	}
	return 0
}

// ValidateSettings rejects naming settings outside the accepted bounds.
func ValidateSettings(max, interval *int) error {
	if max != nil && (*max < 1 || *max > MaxNamingChanges) {
		return i18n.Err("assistant-profile.bad_agent_naming_max")
	}
	if interval != nil && (*interval < 0 || *interval > MaxNamingInterval) {
		return i18n.Err("assistant-profile.bad_agent_naming_interval")
	}
	return nil
}
