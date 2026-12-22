package devices

import (
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
	"github.com/nwverse/persona-extensions/extensions/health/internal/healthtest"
)

var testNow = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

func testDevice(id string, online bool, permission Permission) Device {
	return Device{
		ID: id, Name: "Test Phone", Online: online, Permission: permission,
		ProtocolVersions: []int{ProtocolVersion},
		Types: []TypeSupport{
			{Type: TypeSteps, Unit: "steps", Read: true},
			{Type: TypeHeartRate, Unit: "bpm", Read: true},
			{Type: TypeActiveEnergy, Unit: "kcal", Read: true, Write: true},
		},
		SnapshotAt: testNow,
	}
}

type testEnv struct {
	store     *MemoryStore
	transport *MemoryTransport
	clock     *healthtest.Clock
	devices   *Devices
}

func newTestEnv(t *testing.T, configure func(*Options)) *testEnv {
	t.Helper()
	store := NewMemoryStore()
	transport := NewMemoryTransport(testDevice("phone-selected", true, PermissionGranted))
	clock := healthtest.NewClock(testNow)
	options := Options{
		Store: store, Transport: transport, Clock: clock, Locale: "en",
		InstallationID: "install-1", DeviceID: "phone-selected", UserTimezone: "UTC",
	}
	if configure != nil {
		configure(&options)
	}
	service, err := New(options)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return &testEnv{store: store, transport: transport, clock: clock, devices: service}
}

func testCaller(t *testing.T) VerifiedCaller {
	t.Helper()
	caller, err := BindCaller("install-1", HealthSpaceID, "", SourceShortcut)
	if err != nil {
		t.Fatalf("BindCaller: %v", err)
	}
	return caller
}

func approvedCaller(t *testing.T, requestID string) VerifiedCaller {
	t.Helper()
	caller, err := BindApprovedCaller("install-1", HealthSpaceID, "", SourceTool, requestID)
	if err != nil {
		t.Fatalf("BindApprovedCaller: %v", err)
	}
	return caller
}

func pageRequest(lang, state, action string, access healthapi.Access) healthapi.PageRequest {
	return healthapi.PageRequest{
		UIRequest: &ext.UIRequest{UIParams: wire.UIParams{Locale: lang, State: state, Action: action, TZ: "UTC"}},
		Access:    access,
	}
}

func pageRequestWithValues(lang, state, action string, values map[string]string, access healthapi.Access) healthapi.PageRequest {
	req := pageRequest(lang, state, action, access)
	req.Values = values
	return req
}

func readyAccess() healthapi.Access {
	return healthtest.Allow(healthapi.CapabilityDeviceWrite)
}

func testWorkoutReport(id string) WorkoutReport {
	start := time.Date(2026, 12, 23, 0, 30, 0, 0, time.UTC)
	return WorkoutReport{
		ID: id, Title: "Morning run", Activity: "running", Source: "watch",
		Start: start, End: start.Add(time.Hour), Duration: 3600, Timezone: "America/Los_Angeles",
	}
}
