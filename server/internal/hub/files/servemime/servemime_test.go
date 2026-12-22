package servemime

import "testing"

func TestServedTypes(t *testing.T) {
	for raw, want := range map[string][2]string{
		"":                          {"application/octet-stream", ""},
		"text":                      {"application/octet-stream", ""},
		"application/pdf; x=1":      {"application/pdf", "application/pdf"},
		"Text/Plain; charset=utf-8": {"text/plain; charset=utf-8", "text/plain"},
	} {
		if ct, mt := ContentType(raw); ct != want[0] || mt != want[1] {
			t.Errorf("ContentType(%q) = %q, %q; want %q, %q", raw, ct, mt, want[0], want[1])
		}
	}
	if got := Disposition("attachment", "a b.txt"); got != `attachment; filename="a b.txt"` {
		t.Errorf("Disposition = %q", got)
	}
	if !Inline("image/png") || !Inline("application/pdf") || Inline("text/html") {
		t.Error("Inline: only images, media and PDF")
	}
	if mt, ok := Thumb("image/png; q=1"); !ok || mt != "image/png" {
		t.Errorf("Thumb(png) = %q, %v", mt, ok)
	}
	if _, ok := Thumb("image/svg+xml"); ok {
		t.Error("Thumb accepted SVG")
	}
	if SessionImage("image/jpg") != "image/jpeg" || SessionImage("text/html") != "application/octet-stream" {
		t.Error("SessionImage")
	}
}
