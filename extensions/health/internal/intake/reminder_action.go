package intake

import (
	"context"
	"strings"
)

// ReminderAction is one authenticated response to a water notification.
type ReminderAction string

const (
	ReminderDrink  ReminderAction = "drink"
	ReminderLog    ReminderAction = "log"
	ReminderSnooze ReminderAction = "snooze"
)

// ReminderResponse is the typed form of the old notification action request.
// ReminderID is the stable occurrence identifier from the notification.
type ReminderResponse struct {
	ReminderID string
	Action     ReminderAction
	Amount     string
}

// ReminderResponseResult reports the confirmed entry or snooze and today's
// water total for the notification's limited response UI.
type ReminderResponseResult struct {
	Entry   Entry
	Changed bool
	Snoozed bool
	Today   Amount
	Goal    int
}

// RespondToReminder handles the narrow notification-button flow. Integration
// must authenticate the notification/device action before calling this method;
// it is not a general page-write bypass. Drink and log derive the same stable
// entry ID from the reminder and action, so a repeated tap or lost response does
// not add a second glass.
func (in *Intake) RespondToReminder(ctx context.Context, response ReminderResponse) (ReminderResponseResult, error) {
	if response.ReminderID == "" || len(response.ReminderID) > 128 ||
		strings.TrimSpace(response.ReminderID) != response.ReminderID ||
		strings.ContainsAny(response.ReminderID, "\x00\r\n") {
		return ReminderResponseResult{}, ErrInvalidEntry
	}
	switch response.Action {
	case ReminderSnooze:
		if _, err := in.Snooze(ctx, in.clock.Now()); err != nil {
			return ReminderResponseResult{}, err
		}
		dashboard, err := in.dashboard(ctx, in.clock.Now(), in.location, 1)
		if err != nil {
			return ReminderResponseResult{}, err
		}
		return ReminderResponseResult{Snoozed: true, Today: dashboard.Water.Today, Goal: dashboard.Water.Goal}, nil
	case ReminderDrink, ReminderLog:
		settings, err := in.loadSettings(ctx)
		if err != nil {
			return ReminderResponseResult{}, err
		}
		amount := AmountFromTenths(int64(settings.Water.Cup) * 10)
		if response.Action == ReminderLog {
			amount, err = ParseAmount(KindWater, response.Amount)
			if err != nil {
				return ReminderResponseResult{}, err
			}
		}
		entry, changed, err := in.Log(ctx, AddEntry{
			ID:     reminderEntryID(response.ReminderID, string(response.Action)),
			Kind:   KindWater,
			Amount: amount,
		})
		if err != nil {
			return ReminderResponseResult{}, err
		}
		dashboard, err := in.dashboard(ctx, in.clock.Now(), in.location, 1)
		if err != nil {
			return ReminderResponseResult{}, err
		}
		return ReminderResponseResult{
			Entry: entry, Changed: changed, Today: dashboard.Water.Today, Goal: dashboard.Water.Goal,
		}, nil
	default:
		return ReminderResponseResult{}, ErrInvalidEntry
	}
}
