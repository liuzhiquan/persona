package taskcaps

import "testing"

func TestIsPhoneHealthTool(t *testing.T) {
	for _, name := range []string{"phone_health_summary", "phone_health_samples", "phone_health_write_sample", "phone_workouts_list", "phone_workout_detail"} {
		if !IsPhoneHealthTool(name) {
			t.Errorf("IsPhoneHealthTool(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"phone_calendar_events", "phone_device_info", "phone_location_current"} {
		if IsPhoneHealthTool(name) {
			t.Errorf("IsPhoneHealthTool(%q) = true, want false", name)
		}
	}
}

func TestHealthModuleAllowed(t *testing.T) {
	cases := []struct {
		name      string
		connected bool
		raw       []string
		effective []string
		want      bool
	}{
		{"unconnected before handshake", false, nil, nil, false},
		{"disconnected with stale features", false, []string{"modules", "module.health"}, []string{"modules", "module.health"}, false},
		{"connected publishing without health", true, []string{"modules", "module.voice"}, []string{"modules", "module.voice"}, false},
		{"connected publishing with health", true, []string{"modules", "module.health"}, []string{"modules", "module.health"}, true},
		{"older manager without modules marker", true, []string{"file_upload"}, []string{"file_upload"}, false},
		{"effective override disables health", true, []string{"modules", "module.health"}, []string{"modules"}, false},
	}
	for _, tc := range cases {
		if got := HealthModuleAllowed(tc.connected, tc.raw, tc.effective); got != tc.want {
			t.Errorf("%s: HealthModuleAllowed = %v, want %v", tc.name, got, tc.want)
		}
	}
}
