// Package servemime decides how the hub labels a computer's file in an HTTP response: a safe Content-Type from the
// MIME type the node reports, the Content-Disposition, whether a browser may show it in place, and the image types a
// thumbnail or a session image may be served as. Pure; the hub's download, archive, thumbnail and image routes call it.
//
//persona:layer library
package servemime

import (
	"mime"
	"strings"
)

// ContentType parses a node-supplied MIME type into a safe Content-Type header value and its canonical lowercase
// type/subtype. Malformed, empty, or slashless values fall back to application/octet-stream (with an empty mediaType
// so the response stays an attachment and sandboxed). application/pdf is emitted without parameters because it is the
// only type served without Content-Security-Policy: sandbox.
func ContentType(raw string) (contentType, mediaType string) {
	mt, params, err := mime.ParseMediaType(raw)
	if err != nil {
		return "application/octet-stream", ""
	}
	typ, sub, ok := strings.Cut(mt, "/")
	if !ok || typ == "" || sub == "" {
		return "application/octet-stream", ""
	}
	if mt == "application/pdf" {
		return "application/pdf", "application/pdf"
	}
	if formatted := mime.FormatMediaType(mt, params); formatted != "" {
		return formatted, mt
	}
	return mt, mt
}

// Disposition is the Content-Disposition header for a file served as disposition ("attachment" or "inline") under
// filename, encoded as the header needs; the bare disposition when the name cannot be written.
func Disposition(disposition, filename string) string {
	if cd := mime.FormatMediaType(disposition, map[string]string{"filename": filename}); cd != "" {
		return cd
	}
	return disposition
}

// Inline: what a browser may show in place (?inline=1: <img>, <video>, <audio>, a PDF in a frame); anything
// else is always downloaded. Expects a canonical type/subtype from ContentType. HTML is previewed from file.read
// text in a sandboxed frame (docs/protocol/protocol.md "File preview").
func Inline(mt string) bool {
	return strings.HasPrefix(mt, "image/") || strings.HasPrefix(mt, "video/") || strings.HasPrefix(mt, "audio/") ||
		mt == "application/pdf"
}

// Thumb allows only raster image formats for thumbnails: nodes always rasterize thumbnails (even for SVGs),
// so rejecting image/svg+xml and malformed MIME values prevents active content on the hub origin.
func Thumb(raw string) (string, bool) {
	mt, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "", false
	}
	switch mt {
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/avif", "image/bmp", "image/tiff":
		return mt, true
	default:
		return "", false
	}
}

// SessionImage returns a canonical lowercase allowlisted image MIME type (without parameters),
// or "application/octet-stream" for empty, malformed, unknown, or non-image values so the hub's session image
// never emits active HTML/XML document MIME types (other than sandboxed attachment image/svg+xml)
// or bogus subtypes.
func SessionImage(raw string) string {
	mt, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return "application/octet-stream"
	}
	switch mt {
	case "image/jpg":
		return "image/jpeg"
	case "image/png", "image/jpeg", "image/webp", "image/gif", "image/avif", "image/bmp", "image/tiff",
		"image/x-icon", "image/vnd.microsoft.icon", "image/heic", "image/heif", "image/jxl", "image/svg+xml":
		return mt
	default:
		return "application/octet-stream"
	}
}
