package devices

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

// TellState is the independently observable lifecycle of a told entry.
// Received means persisted; delivered means the trusted host accepted it into
// the normal conversation pipeline; executed means that pipeline reported the
// turn actually ran. A delivery acknowledgement never implies execution.
type TellState string

const (
	TellReceived  TellState = "received"
	TellDelivered TellState = "delivered"
	TellExecuted  TellState = "executed"
)

// Valid reports whether s is one of the three lifecycle states.
func (s TellState) Valid() bool {
	switch s {
	case TellReceived, TellDelivered, TellExecuted:
		return true
	default:
		return false
	}
}

// TellRequest is the owner's sentence from a shortcut, watch action or typed
// tool. It intentionally has no conversation, machine, space, source or
// approval fields: those come only from VerifiedCaller.
type TellRequest struct {
	ClientID string `json:"client_id"`
	Text     string `json:"text"`
}

// ParseTellRequest decodes a device upload and rejects self-reported routing
// or source fields instead of ignoring them.
func ParseTellRequest(body []byte) (TellRequest, error) {
	var req TellRequest
	if err := decodeStrictJSON(body, &req); err != nil {
		return TellRequest{}, ErrInvalidQuery
	}
	req.ClientID = strings.TrimSpace(req.ClientID)
	if !validClientID(req.ClientID) {
		return TellRequest{}, ErrInvalidQuery
	}
	text, err := cleanTellText(req.Text)
	if err != nil {
		return TellRequest{}, err
	}
	req.Text = text
	return req, nil
}

// ReceiveTellCommand is the explicit domain mapping produced from a verified
// request. Space and Installation come from the caller binding; Source comes
// from the authenticated channel. There is deliberately no session field.
type ReceiveTellCommand struct {
	InstallationID string
	SpaceID        string
	ClientID       string
	Text           string
	Source         CallerSource
	IdempotencyKey string
	ReceivedAt     time.Time
}

// MapTellRequest validates a request and maps it to the domain command. The
// caller must already be verified; service methods also check the bound space.
func MapTellRequest(caller VerifiedCaller, req TellRequest, now time.Time) (ReceiveTellCommand, error) {
	if !caller.valid {
		return ReceiveTellCommand{}, ErrUnverifiedCaller
	}
	clientID := strings.TrimSpace(req.ClientID)
	if !validClientID(clientID) {
		return ReceiveTellCommand{}, ErrInvalidQuery
	}
	text, err := cleanTellText(req.Text)
	if err != nil {
		return ReceiveTellCommand{}, err
	}
	key := tellIdempotencyKey(caller.installationID, clientID)
	return ReceiveTellCommand{
		InstallationID: caller.installationID,
		SpaceID:        caller.spaceID,
		ClientID:       clientID,
		Text:           text,
		Source:         caller.source,
		IdempotencyKey: key,
		ReceivedAt:     now.UTC(),
	}, nil
}

func validClientID(id string) bool {
	if len(id) < 8 || len(id) > 128 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == '-', r == ':':
		default:
			return false
		}
	}
	return true
}

func tellIdempotencyKey(installationID, clientID string) string {
	sum := sha256.Sum256([]byte(installationID + "\x00" + clientID))
	return "tell_" + hex.EncodeToString(sum[:16])
}

// Tell is one persisted inbox entry. Session and machine identifiers are not
// part of this record: the trusted host owns destination selection.
type Tell struct {
	ID             string       `json:"id"`
	InstallationID string       `json:"-"`
	ClientID       string       `json:"-"`
	Text           string       `json:"text,omitempty"`
	Source         CallerSource `json:"source"`
	State          TellState    `json:"state"`
	ReceivedAt     time.Time    `json:"received_at"`
	DeliveredAt    time.Time    `json:"delivered_at,omitempty"`
	ExecutedAt     time.Time    `json:"executed_at,omitempty"`
	Attempts       int          `json:"attempts"`
	LastFailure    string       `json:"last_failure,omitempty"`
	DeliveryID     string       `json:"-"`
	ExecutionID    string       `json:"-"`
}

// TellReceipt is the idempotent answer to receiving a sentence.
type TellReceipt struct {
	Tell      Tell `json:"tell"`
	Duplicate bool `json:"duplicate"`
}

// TellCounts are aggregate state counts for the home status and page overview.
type TellCounts struct {
	Received  int `json:"received"`
	Delivered int `json:"delivered"`
	Executed  int `json:"executed"`
}

// Total returns all retained entries.
func (c TellCounts) Total() int { return c.Received + c.Delivered + c.Executed }

// TellQuery pages the inbox.
type TellQuery struct {
	Limit  int    `json:"limit,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// TellPage is one bounded inbox page.
type TellPage struct {
	Items      []Tell `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
	HasMore    bool   `json:"has_more"`
}

// TellStore is the persistence port. CreateTell is idempotent on
// (installation, client ID). The Mark methods enforce forward-only lifecycle
// transitions and are idempotent for an already-reached later state.
type TellStore interface {
	CreateTell(ctx context.Context, tell Tell) (Tell, bool, error)
	GetTell(ctx context.Context, id string) (Tell, bool, error)
	ListTells(ctx context.Context, q TellQuery) (TellPage, error)
	TellCounts(ctx context.Context) (TellCounts, error)
	MarkTellDelivered(ctx context.Context, id, deliveryID string, at time.Time) (Tell, error)
	MarkTellExecuted(ctx context.Context, id, executionID string, at time.Time) (Tell, error)
	RecordTellAttempt(ctx context.Context, id, failure string, at time.Time) (Tell, error)
}

// TellDeliveryCommand is sent to the trusted host pipeline. It carries the
// verified installation/space binding and an idempotency key, but no session,
// machine, scheduler task or approval bypass.
type TellDeliveryCommand struct {
	TellID         string
	InstallationID string
	SpaceID        string
	Text           string
	Source         CallerSource
	IdempotencyKey string
}

// TellDeliveryResult is one send attempt answer. Unknown means the transport
// may have delivered it but the acknowledgement was lost.
type TellDeliveryResult struct {
	DeliveryID string
	Accepted   bool
	Unknown    bool
}

// TellDeliveryReceipt is the original answer looked up after an unknown send.
type TellDeliveryReceipt struct {
	Key         string
	DeliveryID  string
	Accepted    bool
	DeliveredAt time.Time
}

// TellDelivery is the host-controlled conversation port. Implementations must
// deduplicate IdempotencyKey and must not expose arbitrary session selection.
type TellDelivery interface {
	DeliverTell(ctx context.Context, cmd TellDeliveryCommand) (TellDeliveryResult, error)
	TellDeliveryReceipt(ctx context.Context, key string) (TellDeliveryReceipt, bool, error)
}

// HealthTell owns receive, delivery and execution transitions.
type HealthTell struct {
	store          TellStore
	delivery       TellDelivery
	clock          healthapi.Clock
	spaceID        string
	installationID string
}

// NewHealthTell constructs the inbox. A nil store fails closed on every write;
// a nil delivery leaves entries received until the integration supplies one.
func NewHealthTell(store TellStore, delivery TellDelivery, clock healthapi.Clock) *HealthTell {
	if clock == nil {
		clock = healthapi.SystemClock{}
	}
	return &HealthTell{store: store, delivery: delivery, clock: clock, spaceID: HealthSpaceID}
}

func (h *HealthTell) bind(spaceID, installationID string) {
	if spaceID != "" {
		h.spaceID = spaceID
	}
	h.installationID = installationID
}

func (h *HealthTell) now() time.Time { return h.clock.Now().UTC() }

// Receive validates the verified caller, maps the request and persists it.
// Repeating the same client ID returns the original entry and Duplicate=true.
func (h *HealthTell) Receive(ctx context.Context, caller VerifiedCaller, req TellRequest) (TellReceipt, error) {
	if err := caller.check(h.spaceID, h.installationID); err != nil {
		return TellReceipt{}, err
	}
	cmd, err := MapTellRequest(caller, req, h.now())
	if err != nil {
		return TellReceipt{}, err
	}
	if h.store == nil {
		return TellReceipt{}, ErrUnavailable
	}
	tell := Tell{
		ID:             newID("tell"),
		InstallationID: cmd.InstallationID,
		ClientID:       cmd.ClientID,
		Text:           cmd.Text,
		Source:         cmd.Source,
		State:          TellReceived,
		ReceivedAt:     cmd.ReceivedAt,
	}
	stored, created, err := h.store.CreateTell(ctx, tell)
	if err != nil {
		return TellReceipt{}, err
	}
	return TellReceipt{Tell: stored, Duplicate: !created}, nil
}

// Get returns one entry for the authenticated page/detail view.
func (h *HealthTell) Get(ctx context.Context, id string) (Tell, bool, error) {
	if h.store == nil {
		return Tell{}, false, ErrUnavailable
	}
	if !validRoutingValue(id, 128) {
		return Tell{}, false, ErrInvalidQuery
	}
	return h.store.GetTell(ctx, id)
}

// List returns a bounded inbox page.
func (h *HealthTell) List(ctx context.Context, q TellQuery) (TellPage, error) {
	if h.store == nil {
		return TellPage{}, ErrUnavailable
	}
	q.Limit = clampPageSize(q.Limit)
	if q.Cursor != "" && len(q.Cursor) > 1024 {
		return TellPage{}, ErrInvalidQuery
	}
	return h.store.ListTells(ctx, q)
}

// Counts returns aggregate state counts.
func (h *HealthTell) Counts(ctx context.Context) (TellCounts, error) {
	if h.store == nil {
		return TellCounts{}, ErrUnavailable
	}
	return h.store.TellCounts(ctx)
}

// MarkExecuted records the host's execution fact. Skipping the delivered state
// is rejected; a repeated execution callback is idempotent. The caller is the
// verified host/space binding, not a session supplied in request arguments.
func (h *HealthTell) MarkExecuted(ctx context.Context, caller VerifiedCaller, id, executionID string) (Tell, error) {
	if err := caller.check(h.spaceID, h.installationID); err != nil {
		return Tell{}, err
	}
	if h.store == nil {
		return Tell{}, ErrUnavailable
	}
	if !validRoutingValue(id, 128) || !validRoutingValue(executionID, 128) {
		return Tell{}, ErrInvalidQuery
	}
	return h.store.MarkTellExecuted(ctx, id, executionID, h.now())
}

// DeliverOne attempts one received entry. Unknown acknowledgements first look
// up the original idempotency key; only a found accepted receipt advances the
// state, and no blind second send happens inside the uncertain call.
func (h *HealthTell) DeliverOne(ctx context.Context, id string) (Tell, error) {
	if h.store == nil || h.delivery == nil {
		return Tell{}, ErrUnavailable
	}
	tell, ok, err := h.store.GetTell(ctx, id)
	if err != nil {
		return Tell{}, err
	}
	if !ok {
		return Tell{}, ErrNotFound
	}
	if tell.State != TellReceived {
		return tell, nil
	}
	cmd := TellDeliveryCommand{
		TellID:         tell.ID,
		InstallationID: tell.InstallationID,
		SpaceID:        h.spaceID,
		Text:           tell.Text,
		Source:         tell.Source,
		IdempotencyKey: "health-tell:" + tell.ID,
	}
	result, err := h.delivery.DeliverTell(ctx, cmd)
	unknown := errors.Is(err, ErrDeliveryUnknown) || (err == nil && result.Unknown)
	if err != nil && !unknown {
		_, _ = h.store.RecordTellAttempt(ctx, id, failureCode(err), h.now())
		return tell, err
	}
	if unknown {
		receipt, found, lookupErr := h.delivery.TellDeliveryReceipt(ctx, cmd.IdempotencyKey)
		if lookupErr != nil {
			_, _ = h.store.RecordTellAttempt(ctx, id, "receipt_lookup_failed", h.now())
			return tell, lookupErr
		}
		if !found || !receipt.Accepted {
			_, _ = h.store.RecordTellAttempt(ctx, id, "delivery_unknown", h.now())
			return tell, ErrDeliveryUnknown
		}
		return h.store.MarkTellDelivered(ctx, id, receipt.DeliveryID, h.now())
	}
	if !result.Accepted {
		_, _ = h.store.RecordTellAttempt(ctx, id, "not_accepted", h.now())
		return tell, ErrUnavailable
	}
	return h.store.MarkTellDelivered(ctx, id, result.DeliveryID, h.now())
}

// DeliverPending walks every inbox page past completed entries and sends
// received ones oldest first, stopping on the first unresolved delivery or
// after limit attempts. The caller is the trusted integration's worker; this
// method never starts a goroutine or writes a schedule.
func (h *HealthTell) DeliverPending(ctx context.Context, limit int) (DeliverRound, error) {
	limit = clampPageSize(limit)
	round := DeliverRound{}
	cursor := ""
	for {
		if err := ctx.Err(); err != nil {
			return round, err
		}
		page, err := h.List(ctx, TellQuery{Limit: limit, Cursor: cursor})
		if err != nil {
			return round, err
		}
		for _, tell := range page.Items {
			if tell.State != TellReceived {
				continue
			}
			round.Attempted++
			updated, err := h.DeliverOne(ctx, tell.ID)
			if err != nil {
				round.Unknown = errors.Is(err, ErrDeliveryUnknown)
				return round, err
			}
			if updated.State == TellDelivered || updated.State == TellExecuted {
				round.Delivered++
			}
			if round.Attempted >= limit {
				return round, nil
			}
		}
		if !page.HasMore {
			break
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			return round, ErrUnavailable
		}
		cursor = page.NextCursor
	}
	return round, nil
}

// DeliverRound summarizes one worker pass.
type DeliverRound struct {
	Attempted int  `json:"attempted"`
	Delivered int  `json:"delivered"`
	Unknown   bool `json:"unknown"`
}

func failureCode(err error) string {
	switch {
	case errors.Is(err, ErrOffline):
		return "offline"
	case errors.Is(err, ErrPermission):
		return "permission"
	case errors.Is(err, ErrDeliveryUnknown):
		return "delivery_unknown"
	default:
		return "unavailable"
	}
}

// tellError maps domain failures to protocol errors for tools and actions.
func tellError(err error) error {
	var unavailable *UnavailableError
	switch {
	case errors.As(err, &unavailable):
		return &ext.Error{Code: "unavailable", Message: string(unavailable.Availability)}
	case errors.Is(err, ErrUnverifiedCaller), errors.Is(err, ErrSpaceMismatch), errors.Is(err, ErrSessionMismatch):
		return &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: "verified caller context required"}
	case errors.Is(err, ErrApproval), errors.Is(err, ErrWriteDenied):
		return &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: "write approval required"}
	case errors.Is(err, ErrNotFound):
		return &ext.Error{Code: "not_found", Message: "not found"}
	case errors.Is(err, ErrInvalidTransition):
		return &ext.Error{Code: "conflict", Message: "invalid state transition"}
	case errors.Is(err, ErrInvalidQuery):
		return &ext.Error{Code: "invalid_params", Message: "invalid request"}
	default:
		return err
	}
}
