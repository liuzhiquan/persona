package convswitch

import (
	"context"
	"encoding/json"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/rpc"
)

// SwitchingReason is the reason a send refused while its conversation moves to another launcher carries.
const SwitchingReason = "switching"

// SwitchingRefusalOptions supplies the clock and preparation bound used by the refusal's progress fields.
type SwitchingRefusalOptions struct {
	now            time.Time
	prepareLimit   time.Duration
	directionClear func(raw json.RawMessage) (*LogicalSwitchRequest, error)
}

// NewSwitchingRefusalOptions binds the root's clock, switch preparation limit, and direction-clear decoder.
func NewSwitchingRefusalOptions(now time.Time, prepareLimit time.Duration, directionClear func(json.RawMessage) (*LogicalSwitchRequest, error)) SwitchingRefusalOptions {
	return SwitchingRefusalOptions{now: now, prepareLimit: prepareLimit, directionClear: directionClear}
}

type switchingRefusalTarget struct {
	Launcher string `json:"launcher,omitempty"`
	Model    string `json:"model,omitempty"`
	Runtime  string `json:"runtime,omitempty"`
	Channel  string `json:"channel,omitempty"`
}

// SwitchingRefusal formats the busy refusal for a send held by an in-flight conversation switch. Only the requested
// target's four public fields are copied; an unreadable request omits the target without failing the refusal.
func SwitchingRefusal(ctx context.Context, c *db.LogicalConversation, opts SwitchingRefusalOptions) error {
	data := map[string]any{
		"delivered": "none",
		"reason":    SwitchingReason,
		"retryable": true,
	}
	if c != nil && c.Switch != nil {
		sw := c.Switch
		if sw.OperationID != "" {
			data["operation_id"] = sw.OperationID
		}
		if sw.Phase != "" {
			data["phase"] = sw.Phase
		}
		if !sw.CreatedAt.IsZero() && (sw.Phase == "preparing" || sw.Phase == "prepared" || sw.Phase == "in_doubt") {
			expiresAt := sw.CreatedAt.Add(opts.prepareLimit)
			data["expires_at"] = expiresAt.UTC().Format(time.RFC3339Nano)
			retryAfter := expiresAt.Sub(opts.now).Milliseconds()
			if retryAfter < 0 {
				retryAfter = 0
			}
			data["retry_after_ms"] = retryAfter
		}
		if target := switchingRefusalTargetFrom(sw.Request, opts.directionClear); target != nil {
			data["target"] = target
		}
	}
	raw, err := json.Marshal(data)
	if err != nil {
		// String and number values cannot fail to marshal; keep the historical minimum body as a safe fallback.
		raw = json.RawMessage(`{"delivered":"none","reason":"` + SwitchingReason + `","retryable":true}`)
	}
	return &rpc.Error{Code: assistantwire.CodeConversationBusy, Message: i18n.T(i18n.From(ctx), "assistant-conversation_segments.switching"),
		Data: raw}
}

func switchingRefusalTargetFrom(raw json.RawMessage, directionClear func(json.RawMessage) (*LogicalSwitchRequest, error)) *switchingRefusalTarget {
	if len(raw) == 0 {
		return nil
	}
	var p LogicalSwitchRequest
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil
	}
	if directionClear != nil {
		clear, err := directionClear(raw)
		if err != nil {
			return nil
		}
		if clear != nil {
			p = *clear
		}
	}
	if p.Launcher == "" && p.Model == "" && p.Runtime == "" && p.Channel == "" {
		return nil
	}
	return &switchingRefusalTarget{Launcher: p.Launcher, Model: p.Model, Runtime: p.Runtime, Channel: p.Channel}
}
