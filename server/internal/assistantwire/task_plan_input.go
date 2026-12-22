package assistantwire

// PlanValue is one optional JSON field of a to-do plan, kept verbatim so the write parser can distinguish an absent
// field (keep the stored value) from null or an empty string (clear it). It is a named opaque value rather than a
// second weakly typed JSON shape; the Core and personal write paths validate it in tododir.
type PlanValue []byte

// UnmarshalJSON preserves the field's raw JSON, including null.
func (v *PlanValue) UnmarshalJSON(data []byte) error {
	*v = append((*v)[:0], data...)
	return nil
}

// MarshalJSON writes the preserved JSON back; an unset value is null.
func (v PlanValue) MarshalJSON() ([]byte, error) {
	if v == nil {
		return []byte("null"), nil
	}
	return []byte(v), nil
}

// TodoPlanInput is the plan in a to-do POST or PATCH body: due_at (RFC 3339) or due_date (YYYY-MM-DD), remind_at
// (RFC 3339), priority and the placement fields. A field left out is kept; null (or "") clears it. ItemType is
// accepted on the legacy route; the Core Task write boundary uses it to reject another domain's kind. SomedayUntil
// is decoded only so the same boundary can reject it: personal scheduling belongs to the personal-todos module.
type TodoPlanInput struct {
	DueAt          PlanValue `json:"due_at"`
	DueDate        PlanValue `json:"due_date"`
	RemindAt       PlanValue `json:"remind_at"`
	SomedayUntil   PlanValue `json:"someday_until"`
	Priority       *string   `json:"priority"`
	Audience       *string   `json:"audience"`
	DirectionID    *string   `json:"direction_id"`
	ConversationID *string   `json:"conversation_id"`
	WaitingKind    *string   `json:"waiting_kind"`
	WaitingOn      *string   `json:"waiting_on"`
	ItemType       *string   `json:"item_type"`
}
