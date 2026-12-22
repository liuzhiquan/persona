package meetingbook

import (
	"context"
	"errors"
)

// Host-port failures shared by the Assistant adapter and the Manager transport. Validation that can be decided from
// the request happens in the transport; these are the backend's authorization and availability classifications.
var (
	// ErrHostPortUnavailable means the current build has no live implementation (for example no database or no model
	// component). The UDS answers 503 and the extension keeps its pending work.
	ErrHostPortUnavailable = errors.New("recording host port is unavailable")
	// ErrOwnerActionRequired refuses an owner-selected Agent action without a fresh opaque confirmation.
	ErrOwnerActionRequired = errors.New("owner action confirmation is required")
	// ErrOwnerActionInvalid refuses an OwnerActionRef that is expired, replayed or bound to another resource.
	ErrOwnerActionInvalid = errors.New("owner action confirmation is invalid")
	// ErrBoundTargetForbidden refuses a session outside the mode's current binding.
	ErrBoundTargetForbidden = errors.New("session is not bound to this recording")
	// ErrSourceTodoBindingInvalid refuses a prior todo id that is not the deterministic id of this recording action.
	ErrSourceTodoBindingInvalid = errors.New("prior todo does not belong to this recording action")
)

// ConsumedOwnerAction is the proof the Manager obtained by atomically consuming an OwnerActionRef. It travels only in
// the call context inside the Assistant process; a request body or extension cannot set it.
type consumedOwnerAction struct {
	ApproverDevice string
	Purpose        string
	RecordingID    string
	MachineID      string
	SessionID      string
}

// ConsumedOwnerAction is the exported alias of the in-context proof shape.
type ConsumedOwnerAction = consumedOwnerAction

type consumedOwnerActionKey struct{}

// WithConsumedOwnerAction attaches a Manager-verified one-time owner grant to a backend call.
func WithConsumedOwnerAction(ctx context.Context, action consumedOwnerAction) context.Context {
	return context.WithValue(ctx, consumedOwnerActionKey{}, action)
}

// ConsumedOwnerActionFrom returns the proof attached to ctx.
func ConsumedOwnerActionFrom(ctx context.Context) (ConsumedOwnerAction, bool) {
	action, ok := ctx.Value(consumedOwnerActionKey{}).(ConsumedOwnerAction)
	return action, ok && action.ApproverDevice != ""
}
