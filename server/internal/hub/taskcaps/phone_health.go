package taskcaps

import (
	"slices"
	"strings"
)

const (
	modulesMarker       = "modules"
	healthModuleFeature = "module.health"
)

// IsPhoneHealthTool reports whether name is a phone health or workout tool governed by the Health module.
func IsPhoneHealthTool(name string) bool {
	return strings.HasPrefix(name, "phone_health_") ||
		strings.HasPrefix(name, "phone_workouts_") ||
		strings.HasPrefix(name, "phone_workout_")
}

// IsIPadOSName reports whether osName identifies an iPadOS client.
func IsIPadOSName(osName string) bool {
	s := strings.ToLower(strings.TrimSpace(osName))
	return s == "ipados" || strings.HasPrefix(s, "ipados ")
}

// IsIOSPhoneOSName reports whether osName identifies an iOS (iPhone) client.
func IsIOSPhoneOSName(osName string) bool {
	s := strings.ToLower(strings.TrimSpace(osName))
	return s == "ios" || strings.HasPrefix(s, "ios ")
}

// IsAndroidOSName reports whether osName identifies an Android client.
func IsAndroidOSName(osName string) bool {
	s := strings.ToLower(strings.TrimSpace(osName))
	return s == "android" || strings.HasPrefix(s, "android ")
}

// HealthModuleAllowed reports whether a live default manager explicitly grants phone health tools.
// Strictly requires a live connected manager announcing both "modules" and "module.health"; returns false
// before handshake, during disconnect/restart/switch, and on older managers without "modules".
func HealthModuleAllowed(connected bool, managerFeatures, effectiveModuleFeatures []string) bool {
	if !connected || !slices.Contains(managerFeatures, modulesMarker) {
		return false
	}
	return slices.Contains(effectiveModuleFeatures, healthModuleFeature)
}
