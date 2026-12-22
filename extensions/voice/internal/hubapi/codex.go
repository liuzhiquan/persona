package hubapi

type SessionCapabilities struct {
	Read    bool `json:"read"`
	Send    bool `json:"send"`
	Approve bool `json:"approve"`
	// Close is independent of terminal access. Absent on older nodes, where clients retain terminal-only closing.
	Close *bool `json:"close,omitempty"`
	// Rename permits session.rename's title without a terminal (a runtime's session, #6294). Absent on older nodes,
	// where clients keep renaming for terminal sessions only.
	Rename *bool `json:"rename,omitempty"`
	// Model explicitly permits changing the model through session.modes. Absent preserves older clients' heuristics.
	Model *bool `json:"model,omitempty"`
}
