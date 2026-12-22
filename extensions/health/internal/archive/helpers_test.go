package archive

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthtest"
)

var (
	testDay = time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	testNow = testDay.Add(12 * time.Hour)
)

func testUUID(n int) SampleUUID {
	return SampleUUID(fmt.Sprintf("00000000-0000-4000-8000-%012d", n))
}

func floatPointer(value float64) *float64 { return &value }

func testSample(n int, value float64) UploadSample {
	start := testDay.Add(time.Duration(n) * time.Minute)
	source, device := 0, 0
	return UploadSample{
		UUID:     testUUID(n),
		Start:    At(start),
		End:      At(start.Add(30 * time.Second)),
		Value:    floatPointer(value),
		Unit:     "count/min",
		Source:   &source,
		Device:   &device,
		Metadata: Metadata(`{"HKWasUserEntered":false,"motion":1}`),
	}
}

func testBatch(id string, from, count int) Batch {
	samples := make([]UploadSample, 0, count)
	for i := from; i < from+count; i++ {
		samples = append(samples, testSample(i, float64(60+i%20)))
	}
	return Batch{
		V:       BatchVersion,
		Batch:   BatchID(id),
		Stream:  Stream{Install: "stream-a", TimeZone: "Europe/Berlin", DeviceModel: "Example Model", OSVersion: "26.0", AppVersion: "1.0"},
		Trigger: TriggerForeground,
		Of:      "heart_rate",
		Class:   "quantity",
		Phase:   PhaseIncremental,
		Sources: []Source{{BundleID: "com.example.health", Name: "Example Source", Version: "11.1"}},
		Devices: []Device{{Name: "Example Watch", Model: "Watch", Hardware: "Watch1,1", ProductType: "Watch1,1"}},
		Samples: samples,
	}
}

func commitTestBatch(t *testing.T, store *MemoryStore, batch Batch, now time.Time) Result {
	t.Helper()
	result, err := store.CommitBatch(context.Background(), batch, now)
	if err != nil {
		t.Fatalf("commit %s: %v", batch.Batch, err)
	}
	return result
}

func enableTestArchive(t *testing.T, ctx context.Context, settings SettingsStore) Settings {
	t.Helper()
	current, err := settings.ArchiveSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := settings.CompareAndSetArchiveSettings(ctx, current.Revision, true)
	if err != nil {
		t.Fatal(err)
	}
	return enabled
}

func newTestArchive(t *testing.T) (*Archive, *MemoryStore, *healthtest.Clock) {
	t.Helper()
	clock := healthtest.NewClock(testNow)
	store := NewMemoryStore()
	service, err := New(Options{Store: store, Clock: clock, Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	enableTestArchive(t, context.Background(), store)
	return service, store, clock
}

func sampleByUUID(t *testing.T, store *MemoryStore, id SampleUUID) Sample {
	t.Helper()
	page, err := store.Samples(context.Background(), SampleQuery{Of: "heart_rate", Limit: MaxPageLimit, IncludeDeleted: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range page.Samples {
		if sample.UUID == id {
			return sample
		}
	}
	t.Fatalf("sample %s not found in %d rows", id, len(page.Samples))
	return Sample{}
}

func changeByUUID(t *testing.T, store *MemoryStore, id SampleUUID) Sample {
	t.Helper()
	page, err := store.Changes(context.Background(), 0, MaxPageLimit, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, sample := range page.Changes {
		if sample.UUID == id {
			return sample
		}
	}
	t.Fatalf("change %s not found", id)
	return Sample{}
}

func streamByID(t *testing.T, status Status, id StreamID) StreamStatus {
	t.Helper()
	for _, stream := range status.Streams {
		if stream.Stream == id {
			return stream
		}
	}
	t.Fatalf("stream %s not found in %+v", id, status.Streams)
	return StreamStatus{}
}
