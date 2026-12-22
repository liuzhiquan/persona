package recordingext

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"strings"
	"unicode/utf8"

	"github.com/nwverse/persona/server/extensions/recording/docwriter"
	"github.com/nwverse/persona/server/extensions/recording/materialalgo"
	recwire "github.com/nwverse/persona/server/extensions/recording/materialalgo/wire"
)

const (
	maxPhotoBytes = 1 << 20
	maxPhotoSide  = 4096
)

type photoUploadRequest struct {
	ID      json.RawMessage `json:"id"`
	At      json.RawMessage `json:"at"`
	Mime    json.RawMessage `json:"mime"`
	Data    json.RawMessage `json:"data"`
	Text    json.RawMessage `json:"text"`
	Caption json.RawMessage `json:"caption"`
}

type photoParseError struct {
	code    string
	message string
}

func (e *photoParseError) Error() string { return e.message }

func badPhoto(code, message string) error {
	return &photoParseError{code: code, message: message}
}

// parsePhotoUpload derives the image metadata and idempotency digest that the
// phone deliberately leaves to the server. It mirrors the legacy photo upload
// parser without importing the host recording module.
func parsePhotoUpload(in photoUploadRequest) (docwriter.PhotoInput, error) {
	var out docwriter.PhotoInput
	var id string
	if !givenJSON(in.ID) || json.Unmarshal(in.ID, &id) != nil {
		return out, badPhoto("bad_ask_id", "id must be a recording UUID")
	}
	out.ID = recwire.PhotoID(id)

	if !givenJSON(in.At) || json.Unmarshal(in.At, &out.At) != nil {
		return out, badPhoto("bad_photo_at", "at must be a number")
	}
	if !givenJSON(in.Mime) || json.Unmarshal(in.Mime, &out.Mime) != nil ||
		(out.Mime != materialalgo.MIMEJPEG && out.Mime != materialalgo.MIMEPNG) {
		return out, badPhoto("bad_photo_mime", "mime must be image/jpeg or image/png")
	}

	var data string
	if !givenJSON(in.Data) || json.Unmarshal(in.Data, &data) != nil {
		return out, badPhoto("bad_photo_data", "data must be a base64 image")
	}
	img, err := base64.StdEncoding.DecodeString(data)
	switch {
	case err != nil || len(img) == 0:
		return out, badPhoto("bad_photo_data", "data must be a base64 image")
	case len(img) > maxPhotoBytes:
		return out, badPhoto("photo_too_large", "image data must be at most 1 MiB")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(img))
	if err != nil || "image/"+format != string(out.Mime) || cfg.Width <= 0 || cfg.Height <= 0 {
		return out, badPhoto("bad_photo_data", "data must contain a complete image of the declared type")
	}
	if max(cfg.Width, cfg.Height) > maxPhotoSide {
		return out, badPhoto("photo_too_wide", "image dimensions must be at most 4096 pixels")
	}
	if _, _, err := image.Decode(bytes.NewReader(img)); err != nil {
		return out, badPhoto("bad_photo_data", "data must contain a complete image")
	}

	words := make(map[string]string, 2)
	for _, field := range []struct {
		name string
		raw  json.RawMessage
		max  int
		to   *string
	}{
		{name: "text", raw: in.Text, max: materialalgo.MaxPhotoText, to: &out.Text},
		{name: "caption", raw: in.Caption, max: materialalgo.MaxPhotoCaption, to: &out.Caption},
	} {
		var value string
		if givenJSON(field.raw) && json.Unmarshal(field.raw, &value) != nil {
			return out, badPhoto("bad_ask_field", field.name+" must be a string")
		}
		if utf8.RuneCountInString(value) > field.max {
			return out, badPhoto("photo_field_too_long", field.name+" is too long")
		}
		words[field.name] = value
		*field.to = strings.TrimSpace(value)
	}

	out.Data, out.Width, out.Height = img, cfg.Width, cfg.Height
	canonical, err := json.Marshal([]any{out.At, out.Mime, data, words["text"], words["caption"]})
	if err != nil {
		return docwriter.PhotoInput{}, err
	}
	sum := sha256.Sum256(canonical)
	out.Digest = hex.EncodeToString(sum[:])
	if err := materialalgo.CheckPhoto(out); err != nil {
		return out, badPhoto("bad_ask_id", "id must be a lowercase UUID")
	}
	return out, nil
}

func givenJSON(raw json.RawMessage) bool {
	value := strings.TrimSpace(string(raw))
	return value != "" && value != "null"
}
