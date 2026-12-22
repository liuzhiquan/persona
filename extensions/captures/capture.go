package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Limits copied from the current capture write plane. They keep one note small enough for a model, a list and the
// bounded record store without changing the existing clients' payload expectations.
const (
	textMost        = 32 << 10
	urlMost         = 2048
	activeListMost  = 200
	briefRowsMost   = 5
	briefTitleMost  = 60
	maxSortAttempts = 5
)

var clientOperationIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)

// Source is where a capture came from. It is the same closed vocabulary the current host writer accepts.
type Source string

const (
	SourceShareIOS     Source = "share_ios"
	SourceShareAndroid Source = "share_android"
	SourceWatch        Source = "watch"
	SourceSiri         Source = "siri"
	SourceWeb          Source = "web"
	SourceFeishu       Source = "feishu"
	SourceShortcut     Source = "shortcut"
)

// Kind is the capture payload kind. Images and files are intentionally not part of this staging slice.
type Kind string

const (
	KindText  Kind = "text"
	KindURL   Kind = "url"
	KindVoice Kind = "voice"
)

// Status is a capture's position in the inbox workflow.
type Status string

const (
	StatusNew       Status = "new"
	StatusSorted    Status = "sorted"
	StatusFiled     Status = "filed"
	StatusDismissed Status = "dismissed"
	StatusFailed    Status = "failed"
)

// ActiveStatuses are the rows the active inbox and the waiting brief count. Filed and dismissed rows are history.
func ActiveStatuses() []Status {
	return []Status{StatusNew, StatusSorted, StatusFailed}
}

// Scope is the trusted owner and installation partition for every record operation. It never comes from page
// values, query parameters or the capture payload; the future host record adapter supplies it from authenticated
// process context.
type Scope struct {
	Owner        string
	Installation string
}

func (s Scope) validate() error {
	if !validScopePart(s.Owner) || !validScopePart(s.Installation) {
		return errors.New("trusted owner and installation scope are required")
	}
	return nil
}

func validScopePart(value string) bool {
	return value != "" && len(value) <= 200 && strings.TrimSpace(value) == value &&
		!strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) })
}

// CaptureID identifies one stored capture. The service mints it; it is opaque to clients.
type CaptureID string

// OperationID is the client's own identity for one logical save. The same value is resent after a lost reply and is
// unique within the trusted Scope.
type OperationID string

// Category is one information tag. RemovedByUser tags stay in storage so classification cannot add them back, but
// they are not part of the live category projection.
type Category struct {
	Name          string `json:"name"`
	RemovedByUser bool   `json:"removed_by_user,omitempty"`
}

// Classification is the asynchronous result. Tagged is separate from Categories: a successful tagging call with no
// categories still proves the row was looked at; an untagged row remains sensitive outside the owner-only list.
type Classification struct {
	Title      string     `json:"title,omitempty"`
	Track      string     `json:"track,omitempty"`
	Action     string     `json:"action,omitempty"`
	Confidence float64    `json:"confidence,omitempty"`
	AutoFile   bool       `json:"auto_file,omitempty"`
	Deep       bool       `json:"deep,omitempty"`
	Categories []Category `json:"categories,omitempty"`
	Tagged     bool       `json:"tagged"`
}

// FiledTo says where a classified capture was filed. The first staging slice stores it for the later migration; it
// never writes a file itself.
type FiledTo struct {
	Track string `json:"track,omitempty"`
	Ref   string `json:"ref,omitempty"`
}

// Capture is one persisted quick note. Text and URL are owner data: logs, briefs and non-owner projections must not
// copy them unless Sensitive is false and the caller is the owner-only list.
type Capture struct {
	ID                CaptureID      `json:"id"`
	ClientOperationID OperationID    `json:"client_operation_id"`
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`
	Source            Source         `json:"source"`
	Kind              Kind           `json:"kind"`
	Text              string         `json:"text,omitempty"`
	URL               string         `json:"url,omitempty"`
	SpaceHint         string         `json:"space_hint,omitempty"`
	Status            Status         `json:"status"`
	Classification    Classification `json:"classification"`
	FiledTo           *FiledTo       `json:"filed_to,omitempty"`
	Attempts          int            `json:"attempts,omitempty"`
}

// Untagged reports whether classification has never produced a tag result for this row.
func (c Capture) Untagged() bool { return !c.Classification.Tagged }

// VisibleCategories are the live, non-empty categories after user removals.
func (c Capture) VisibleCategories() []Category {
	out := make([]Category, 0, len(c.Classification.Categories))
	for _, category := range c.Classification.Categories {
		if category.RemovedByUser || strings.TrimSpace(category.Name) == "" {
			continue
		}
		out = append(out, category)
	}
	return out
}

// Sensitive preserves the current product rule: an untagged capture, or one carrying any live category, is named
// nowhere outside the owner-only capture list. Such a row contributes only to counts.
func (c Capture) Sensitive() bool {
	return c.Untagged() || len(c.VisibleCategories()) > 0
}

// SafeTitle returns a one-line title only for a capture allowed to be named in a brief or shared projection. The
// boolean is false for every sensitive row, so callers cannot accidentally fall back to its text or URL.
func (c Capture) SafeTitle() (string, bool) {
	if c.Sensitive() {
		return "", false
	}
	title := oneLine(c.Classification.Title)
	if title == "" {
		title = oneLine(strings.Join([]string{c.Text, c.URL}, " "))
	}
	if title == "" {
		return "", false
	}
	return clipRunes(title, briefTitleMost), true
}

// SafeTrack returns the filed or suggested track only for a capture that may be named outside the list.
func (c Capture) SafeTrack() (string, bool) {
	if c.Sensitive() {
		return "", false
	}
	if c.FiledTo != nil && strings.TrimSpace(c.FiledTo.Track) != "" {
		return oneLine(c.FiledTo.Track), true
	}
	if track := oneLine(c.Classification.Track); track != "" {
		return track, true
	}
	return "", false
}

func oneLine(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func clipRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit]) + "…"
}

// CreateInput is one requested save. All fields are untrusted; Scope is deliberately absent and supplied by the
// service's trusted construction instead.
type CreateInput struct {
	ClientOperationID string
	Source            string
	Kind              string
	Text              string
	URL               string
	SpaceHint         string
}

type normalizedCreate struct {
	OperationID OperationID
	Source      Source
	Kind        Kind
	Text        string
	URL         string
	SpaceHint   string
}

var (
	// ErrStoreUnavailable means no durable store is wired. Callers must not claim that a save succeeded.
	ErrStoreUnavailable = errors.New("capture record store unavailable")
	// ErrInvalidCapture marks a request that failed the same payload rules as the current write plane.
	ErrInvalidCapture = errors.New("invalid capture")
)

func invalidCapture(field string) error {
	return fmt.Errorf("%w: %s", ErrInvalidCapture, field)
}

func normalizeCreate(in CreateInput) (normalizedCreate, error) {
	out := normalizedCreate{
		OperationID: OperationID(in.ClientOperationID),
		Text:        strings.TrimSpace(in.Text),
		URL:         strings.TrimSpace(in.URL),
		SpaceHint:   strings.TrimSpace(in.SpaceHint),
	}
	if !clientOperationIDPattern.MatchString(in.ClientOperationID) {
		return out, invalidCapture("client_operation_id")
	}
	switch Source(in.Source) {
	case SourceShareIOS, SourceShareAndroid, SourceWatch, SourceSiri, SourceWeb, SourceFeishu, SourceShortcut:
		out.Source = Source(in.Source)
	default:
		return out, invalidCapture("source")
	}
	switch Kind(in.Kind) {
	case KindText, KindURL, KindVoice:
		out.Kind = Kind(in.Kind)
	default:
		return out, invalidCapture("kind")
	}
	if len(out.Text) > textMost {
		return out, invalidCapture("text")
	}
	if out.Text == "" && out.URL == "" {
		return out, invalidCapture("text_or_url")
	}
	if out.Kind == KindURL && out.URL == "" {
		return out, invalidCapture("url_required")
	}
	if out.URL != "" {
		u, err := url.Parse(out.URL)
		if err != nil || len(out.URL) > urlMost || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return out, invalidCapture("url")
		}
	}
	if out.SpaceHint != "" && (len(out.SpaceHint) > 128 || strings.ContainsFunc(out.SpaceHint, func(r rune) bool {
		return unicode.IsControl(r)
	})) {
		return out, invalidCapture("space_hint")
	}
	return out, nil
}

// Receipt is the durable acknowledgement. Duplicate is true when this operation ID was already committed; ID and
// Status are then the existing row's current identity and state.
type Receipt struct {
	ID        CaptureID `json:"id"`
	Status    Status    `json:"status"`
	Duplicate bool      `json:"duplicate"`
}

func newCaptureID() (CaptureID, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return CaptureID("cap_" + hex.EncodeToString(raw[:])), nil
}

func newPageOperationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return "ui_" + hex.EncodeToString(raw[:]), nil
}
