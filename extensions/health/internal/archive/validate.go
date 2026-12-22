package archive

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"
)

// Upload and query limits from the raw-sample archive contract.
const (
	MaxItems         = 5000
	MaxCompressed    = 4 << 20
	MaxDecoded       = 24 << 20
	MaxPageLimit     = 2000
	DefaultPageLimit = 500
	MaxRefs          = 1000
	MaxTextBytes     = 256
	MaxAnchorBytes   = 64 << 10
	MaxTypeFilters   = 200
	// ReceiptDays is how long a batch answer is retained for retries.
	ReceiptDays = 30
)

var (
	idPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// Valid reports whether t is a well-formed sample type name. Unknown names are
// accepted; malformed names are not.
func (t SampleType) Valid() bool { return validName(string(t)) }

// Valid reports whether k is a well-formed class name.
func (k Kind) Valid() bool { return validName(string(k)) }

// validName is 1–128 ASCII letters, digits, '_' or '.', starting with a letter.
func validName(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		letter := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
		if i == 0 && !letter {
			return false
		}
		if !letter && !(c >= '0' && c <= '9') && c != '_' && c != '.' {
			return false
		}
	}
	return true
}

// ValidBatchID reports whether id has the batch/stream identifier shape.
func ValidBatchID(id string) bool { return idPattern.MatchString(id) }

// ValidSampleUUID reports whether id is a canonical HealthKit UUID.
func ValidSampleUUID(id SampleUUID) bool { return uuidPattern.MatchString(string(id)) }

func validText(texts ...string) bool {
	for _, text := range texts {
		if len(text) > MaxTextBytes {
			return false
		}
	}
	return true
}

func validIndex(index *int, length int) bool {
	return index == nil || *index >= 0 && *index < length
}

// ValidateBatch checks every field the upload contract constrains. Sample and
// class names are intentionally not compared with an allow-list. now is the
// hub's clock reading, used only for the future-time sanity bound.
func ValidateBatch(b Batch, now time.Time) error {
	if b.V != BatchVersion ||
		!idPattern.MatchString(string(b.Batch)) ||
		!idPattern.MatchString(string(b.Stream.Install)) ||
		!b.Trigger.Valid() || !b.Phase.Valid() || !b.Of.Valid() || !b.Class.Valid() ||
		b.Generation < 0 ||
		len(b.Samples)+len(b.Deleted) > MaxItems ||
		len(b.Sources) > MaxRefs || len(b.Devices) > MaxRefs ||
		len(b.Anchor) > MaxAnchorBytes ||
		!validText(b.Stream.TimeZone, b.Stream.DeviceModel, b.Stream.OSVersion, b.Stream.AppVersion) {
		return fmt.Errorf("%w: header", ErrInvalidBatch)
	}
	for _, source := range b.Sources {
		if !validText(string(source.BundleID), source.Name, source.Version) {
			return fmt.Errorf("%w: source", ErrInvalidBatch)
		}
	}
	for _, device := range b.Devices {
		if !validText(device.Name, device.Model, device.Hardware, string(device.ProductType)) {
			return fmt.Errorf("%w: device", ErrInvalidBatch)
		}
	}

	earliest := time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	latest := now.UTC().Add(24 * time.Hour)
	for i, sample := range b.Samples {
		start, end := sample.Start.Time(), sample.End.Time()
		switch {
		case !ValidSampleUUID(sample.UUID):
			return fmt.Errorf("%w: sample %d uuid", ErrInvalidBatch, i)
		case sample.Start.IsZero() || sample.End.IsZero() || end.Before(start):
			return fmt.Errorf("%w: sample %d interval", ErrInvalidBatch, i)
		case start.Before(earliest) || end.After(latest):
			return fmt.Errorf("%w: sample %d time", ErrInvalidBatch, i)
		case sample.Value != nil && (math.IsNaN(*sample.Value) || math.IsInf(*sample.Value, 0)):
			return fmt.Errorf("%w: sample %d value", ErrInvalidBatch, i)
		case !validText(sample.TZ, sample.ValueLabel, sample.Unit):
			return fmt.Errorf("%w: sample %d text", ErrInvalidBatch, i)
		case !validIndex(sample.Source, len(b.Sources)) || !validIndex(sample.Device, len(b.Devices)):
			return fmt.Errorf("%w: sample %d reference", ErrInvalidBatch, i)
		case len(sample.Associations) > MaxRefs:
			return fmt.Errorf("%w: sample %d associations", ErrInvalidBatch, i)
		case !validStoredObject(sample.Metadata) || !validStoredObject(sample.Extra):
			return fmt.Errorf("%w: sample %d object", ErrInvalidBatch, i)
		}
		for _, association := range sample.Associations {
			if !ValidSampleUUID(association.UUID) || association.Of != "" && !association.Of.Valid() {
				return fmt.Errorf("%w: sample %d association", ErrInvalidBatch, i)
			}
		}
	}
	for i, id := range b.Deleted {
		if !ValidSampleUUID(id) {
			return fmt.Errorf("%w: deletion %d", ErrInvalidBatch, i)
		}
	}
	return nil
}

// DecodeBatch reads an upload body. contentEncoding is "", "identity" or
// "gzip". Compressed bodies are capped at 4 MiB and decompressed bodies at
// 24 MiB; the JSON itself is decoded without rejecting unknown future fields.
func DecodeBatch(body []byte, contentEncoding string) (Batch, error) {
	var out Batch
	encoding := strings.ToLower(strings.TrimSpace(contentEncoding))
	var raw []byte
	switch encoding {
	case "", "identity":
		if len(body) > MaxDecoded {
			return out, ErrPayloadTooLarge
		}
		raw = body
	case "gzip":
		if len(body) > MaxCompressed {
			return out, ErrPayloadTooLarge
		}
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return out, fmt.Errorf("%w: gzip header: %v", ErrInvalidBatch, err)
		}
		raw, err = io.ReadAll(io.LimitReader(zr, MaxDecoded+1))
		closeErr := zr.Close()
		if err != nil {
			return out, fmt.Errorf("%w: gzip body: %v", ErrInvalidBatch, err)
		}
		if closeErr != nil {
			return out, fmt.Errorf("%w: gzip checksum: %v", ErrInvalidBatch, closeErr)
		}
		if len(raw) > MaxDecoded {
			return out, ErrPayloadTooLarge
		}
	default:
		return out, ErrUnsupportedEncoding
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("%w: json: %v", ErrInvalidBatch, err)
	}
	return out, nil
}

// ParseBatch decodes and validates one upload body.
func ParseBatch(body []byte, contentEncoding string, now time.Time) (Batch, error) {
	batch, err := DecodeBatch(body, contentEncoding)
	if err != nil {
		return batch, err
	}
	if err := ValidateBatch(batch, now); err != nil {
		return batch, err
	}
	return batch, nil
}

func normalizeLimit(limit int) (int, error) {
	if limit == 0 {
		return DefaultPageLimit, nil
	}
	if limit < 0 || limit > MaxPageLimit {
		return 0, fmt.Errorf("%w: limit", ErrInvalidQuery)
	}
	return limit, nil
}

func validateTypeFilter(types []SampleType) error {
	if len(types) > MaxTypeFilters {
		return fmt.Errorf("%w: too many types", ErrInvalidQuery)
	}
	for _, of := range types {
		if !of.Valid() {
			return fmt.Errorf("%w: type", ErrInvalidQuery)
		}
	}
	return nil
}
