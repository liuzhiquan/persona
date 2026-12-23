package archive

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strings"
	"testing"
	"time"
)

func TestValidateBatchAcceptsFullFieldsAndFutureNames(t *testing.T) {
	batch := testBatch("b-full", 1, 1)
	batch.Anchor = "opaque-anchor"
	batch.Samples[0].TZ = "Asia/Tokyo"
	batch.Samples[0].ValueLabel = "asleepCore"
	batch.Samples[0].Unit = ""
	batch.Samples[0].Metadata = Metadata(`{"b":1.50,"a":[1,2]}`)
	batch.Samples[0].Extra = Extra(`{"activity_type":37,"duration_s":1800.5}`)
	batch.Samples[0].Associations = []Association{{UUID: testUUID(2), Of: "oxygen_saturation"}}
	if err := ValidateBatch(batch, testNow); err != nil {
		t.Fatalf("full batch: %v", err)
	}

	future := testBatch("b-future", 1, 1)
	future.Of = "a_type_from_a_later_ios"
	future.Class = "a_later_class"
	if err := ValidateBatch(future, testNow); err != nil {
		t.Fatalf("unknown but well-formed sample/class names must be kept: %v", err)
	}
}

func TestValidateBatchRejectsInvalidShapes(t *testing.T) {
	sourceIndex, deviceIndex := 0, 0
	cases := []struct {
		name   string
		mutate func(*Batch)
	}{
		{"version", func(b *Batch) { b.V = 2 }},
		{"batch id", func(b *Batch) { b.Batch = "not a valid id" }},
		{"stream id", func(b *Batch) { b.Stream.Install = "" }},
		{"trigger", func(b *Batch) { b.Trigger = "unknown_timer" }},
		{"phase", func(b *Batch) { b.Phase = "done" }},
		{"sample type starts with digit", func(b *Batch) { b.Of = "1heart" }},
		{"sample type has slash", func(b *Batch) { b.Of = "heart/rate" }},
		{"class too long", func(b *Batch) { b.Class = Kind(strings.Repeat("a", 129)) }},
		{"negative generation", func(b *Batch) { b.Generation = -1 }},
		{"too many items", func(b *Batch) { b.Samples = make([]UploadSample, MaxItems+1) }},
		{"too many sources", func(b *Batch) { b.Sources = make([]Source, MaxRefs+1) }},
		{"too many devices", func(b *Batch) { b.Devices = make([]Device, MaxRefs+1) }},
		{"anchor too large", func(b *Batch) { b.Anchor = Anchor(strings.Repeat("a", MaxAnchorBytes+1)) }},
		{"stream text too long", func(b *Batch) { b.Stream.TimeZone = strings.Repeat("a", MaxTextBytes+1) }},
		{"source text too long", func(b *Batch) { b.Sources[0].Name = strings.Repeat("a", MaxTextBytes+1) }},
		{"device text too long", func(b *Batch) { b.Devices[0].Model = strings.Repeat("a", MaxTextBytes+1) }},
		{"sample uuid", func(b *Batch) { b.Samples[0].UUID = "not-a-uuid" }},
		{"zero start", func(b *Batch) { b.Samples[0].Start = Time{} }},
		{"end before start", func(b *Batch) {
			b.Samples[0].End = At(b.Samples[0].Start.Time().Add(-time.Second))
		}},
		{"start before archive epoch", func(b *Batch) {
			b.Samples[0].Start = At(time.Date(1899, 1, 1, 0, 0, 0, 0, time.UTC))
			b.Samples[0].End = b.Samples[0].Start
		}},
		{"end too far in future", func(b *Batch) { b.Samples[0].End = At(testNow.Add(25 * time.Hour)) }},
		{"nan value", func(b *Batch) { b.Samples[0].Value = floatPointer(math.NaN()) }},
		{"infinite value", func(b *Batch) { b.Samples[0].Value = floatPointer(math.Inf(1)) }},
		{"source index", func(b *Batch) { i := 1; b.Samples[0].Source = &i }},
		{"negative source index", func(b *Batch) { i := -1; b.Samples[0].Source = &i }},
		{"device index", func(b *Batch) { b.Samples[0].Device = &deviceIndex; b.Devices = nil }},
		{"too many associations", func(b *Batch) { b.Samples[0].Associations = make([]Association, MaxRefs+1) }},
		{"association uuid", func(b *Batch) {
			b.Samples[0].Associations = []Association{{UUID: "bad", Of: "heart_rate"}}
		}},
		{"association type", func(b *Batch) {
			b.Samples[0].Associations = []Association{{UUID: testUUID(2), Of: "bad/type"}}
		}},
		{"metadata not object", func(b *Batch) { b.Samples[0].Metadata = Metadata(`{not json`) }},
		{"extra array", func(b *Batch) { b.Samples[0].Extra = Extra(`[]`) }},
		{"deleted uuid", func(b *Batch) { b.Deleted = []SampleUUID{"bad"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			batch := testBatch("b-invalid", 1, 1)
			batch.Samples[0].Source = &sourceIndex
			batch.Samples[0].Device = &deviceIndex
			tc.mutate(&batch)
			if err := ValidateBatch(batch, testNow); !errors.Is(err, ErrInvalidBatch) {
				t.Fatalf("err = %v, want ErrInvalidBatch", err)
			}
		})
	}
}

func TestDecodeBatchIdentityGzipAndUnknownFields(t *testing.T) {
	batch := testBatch("b-decode", 1, 1)
	raw, err := json.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeBatch(raw, "identity")
	if err != nil || decoded.Batch != batch.Batch {
		t.Fatalf("identity: %+v %v", decoded, err)
	}
	if _, err := ParseBatch(raw, "", testNow); err != nil {
		t.Fatalf("parse: %v", err)
	}

	compressed := gzipBytes(t, raw)
	decoded, err = DecodeBatch(compressed, " GZip ")
	if err != nil || decoded.Batch != batch.Batch {
		t.Fatalf("gzip: %+v %v", decoded, err)
	}

	withFuture := append([]byte(nil), raw[:len(raw)-1]...)
	withFuture = append(withFuture, []byte(`,"future_field":{"enabled":true}}`)...)
	if _, err := DecodeBatch(withFuture, ""); err != nil {
		t.Fatalf("unknown future fields must be ignored: %v", err)
	}

	if _, err := DecodeBatch([]byte(`{"v":`), ""); !errors.Is(err, ErrInvalidBatch) {
		t.Fatalf("malformed json: %v", err)
	}
	if _, err := DecodeBatch(nil, "br"); !errors.Is(err, ErrUnsupportedEncoding) {
		t.Fatalf("encoding: %v", err)
	}
}

func TestDecodeBatchEnforcesByteLimits(t *testing.T) {
	if _, err := DecodeBatch(make([]byte, MaxDecoded+1), ""); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("raw limit: %v", err)
	}
	if _, err := DecodeBatch(make([]byte, MaxCompressed+1), "gzip"); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("compressed limit: %v", err)
	}

	var compressed bytes.Buffer
	zw := gzip.NewWriter(&compressed)
	if _, err := io.CopyN(zw, zeroReader{}, int64(MaxDecoded)+1); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeBatch(compressed.Bytes(), "gzip"); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("decompressed limit: %v", err)
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
