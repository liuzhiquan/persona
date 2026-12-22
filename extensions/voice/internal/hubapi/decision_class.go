package hubapi

// DecisionClass identifies which of the owner's six decision classes a trusted
// server-produced card belongs to (docs/assistant/assistant.md "Card ledger").
// Untrusted runtimes and nodes cannot declare it; node/runtimes_events.go and
// assistant/fleet_ix.go strip it from incoming runtime/node interactions.
type DecisionClass string

const (
	DecisionDirection    DecisionClass = "direction"    // 1: goals and direction
	DecisionOwnerKnows   DecisionClass = "owner_knows"  // 2: only the owner knows
	DecisionOutward      DecisionClass = "outward"      // 3: outward as the owner
	DecisionMoney        DecisionClass = "money"        // 4: money
	DecisionIrreversible DecisionClass = "irreversible" // 5: irreversible, never said
	DecisionInPerson     DecisionClass = "in_person"    // 6: only the owner in person
)

// Valid reports whether c names one of the owner's six decision classes.
func (c DecisionClass) Valid() bool {
	switch c {
	case DecisionDirection, DecisionOwnerKnows, DecisionOutward, DecisionMoney, DecisionIrreversible, DecisionInPerson:
		return true
	default:
		return false
	}
}
