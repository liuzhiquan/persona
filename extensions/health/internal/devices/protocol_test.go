package devices

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

func TestOfflineAndDeniedAreExplicitUnavailableNeverEmptyOrAnotherDevice(t *testing.T) {
	ctx := context.Background()
	other := testDevice("phone-other", true, PermissionGranted)
	env := newTestEnv(t, nil)

	env.transport.SetDevices([]Device{testDevice("phone-selected", false, PermissionGranted), other})
	_, err := env.devices.Records(ctx, Query{})
	if !errors.Is(err, ErrOffline) {
		t.Fatalf("offline read: %v", err)
	}
	var unavailable *UnavailableError
	if !errors.As(err, &unavailable) || unavailable.DeviceID != "phone-selected" {
		t.Fatalf("unavailable must name the selected phone: %+v", err)
	}

	env.transport.SetDevices([]Device{testDevice("phone-selected", true, PermissionDenied), other})
	_, err = env.devices.Records(ctx, Query{})
	if !errors.Is(err, ErrPermission) {
		t.Fatalf("denied read: %v", err)
	}
	if !errors.As(err, &unavailable) || unavailable.Availability != AvailabilityPermissionDenied {
		t.Fatalf("denied availability: %+v", err)
	}
}

func TestNoImplicitSelectionOrDeviceSwitch(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, func(options *Options) { options.DeviceID = "" })
	env.transport.SetDevices([]Device{testDevice("phone-only", true, PermissionGranted)})
	if _, err := env.devices.Records(ctx, Query{}); !errors.Is(err, ErrNoDevice) {
		t.Fatalf("no explicit selection: %v", err)
	}
	if _, err := env.devices.Records(ctx, Query{DeviceID: "phone-other"}); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("unknown explicit phone: %v", err)
	}

	selected := newTestEnv(t, nil)
	selected.transport.SetDevices([]Device{
		testDevice("phone-selected", true, PermissionGranted),
		testDevice("phone-other", true, PermissionGranted),
	})
	if _, err := selected.devices.Records(ctx, Query{DeviceID: "phone-other"}); !errors.Is(err, ErrDeviceMismatch) {
		t.Fatalf("query silently switched selected phone: %v", err)
	}
}

func TestQueryBoundsAndWriteConsentGate(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, nil)
	if _, err := env.devices.Records(ctx, Query{Limit: MaxQueryLimit + 1}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("excess limit: %v", err)
	}
	if _, err := env.devices.Records(ctx, Query{Start: testNow.Add(-400 * 24 * time.Hour), End: testNow}); !errors.Is(err, ErrInvalidQuery) {
		t.Fatalf("excess range: %v", err)
	}

	request := WriteRequest{
		DeviceID: "phone-selected", RequestID: "write-request-1", ConsentID: "system-consent",
		Samples: []WriteSample{{
			ClientRecordID: "client-sample-1", Type: TypeActiveEnergy, Value: 12,
			Start: testNow.Add(-time.Hour), End: testNow.Add(-30 * time.Minute),
		}},
	}
	if _, err := env.devices.WriteSamples(ctx, healthapi.NoAccess, request); !errors.Is(err, ErrWriteDenied) {
		t.Fatalf("NoAccess write: %v", err)
	}
	withoutConsent := request
	withoutConsent.ConsentID = ""
	if _, err := env.devices.WriteSamples(ctx, readyAccess(), withoutConsent); !errors.Is(err, ErrWriteDenied) {
		t.Fatalf("missing consent: %v", err)
	}
	receipt, err := env.devices.WriteSamples(ctx, readyAccess(), request)
	if err != nil || !receipt.Accepted || receipt.Applied != 1 {
		t.Fatalf("write receipt=%+v err=%v", receipt, err)
	}
	if writes := env.transport.WriteRequests(); len(writes) != 1 || writes[0].Origin != WriteOrigin {
		t.Fatalf("transport writes=%+v", writes)
	}
}

func TestHealthStatusIsSafeAndDoesNotClaimZeroWhenUnavailable(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, nil)
	_, err := env.devices.tells.Receive(ctx, testCaller(t), TellRequest{ClientID: "client-1", Text: "private health note"})
	if err != nil {
		t.Fatal(err)
	}
	status, err := env.devices.HealthStatus(ctx, healthapi.StatusRequest{Locale: "en", Access: healthapi.NoAccess})
	if err != nil || !status.Ready {
		t.Fatalf("ready status=%+v err=%v", status, err)
	}
	for _, sensitive := range []string{"private health note", "phone-selected", "Test Phone", "install-1", "system-consent"} {
		if strings.Contains(status.Value, sensitive) || strings.Contains(status.Detail, sensitive) {
			t.Fatalf("status leaked %q: %+v", sensitive, status)
		}
	}

	env.transport.SetDevices([]Device{testDevice("phone-selected", false, PermissionDenied)})
	status, err = env.devices.HealthStatus(ctx, healthapi.StatusRequest{Locale: "en", Access: healthapi.NoAccess})
	if err != nil {
		t.Fatal(err)
	}
	if status.Ready || status.Value != "" {
		t.Fatalf("unavailable status must not present a zero value: %+v", status)
	}
	if !strings.Contains(status.Detail, "denied") && !strings.Contains(status.Detail, "offline") {
		t.Fatalf("detail does not explain availability: %+v", status)
	}
}

func TestFeatureRegistration(t *testing.T) {
	env := newTestEnv(t, nil)
	feature := env.devices.Feature()
	if feature.Area != healthapi.AreaDevices || feature.Page == nil || feature.Status == nil {
		t.Fatalf("feature=%+v", feature)
	}
	registry := healthapi.NewRegistry()
	if err := registry.Register(feature); err != nil {
		t.Fatal(err)
	}
	if got, ok := registry.Feature(healthapi.AreaDevices); !ok || got.Page != feature.Page {
		t.Fatalf("registered=%+v ok=%v", got, ok)
	}
	if capability, write := env.devices.WriteCapability(actionDeviceSelect); !write || capability != healthapi.CapabilityDeviceWrite {
		t.Fatalf("select capability=%q write=%v", capability, write)
	}
}
