package assistant

import "github.com/nwverse/persona/server/internal/assistantwire"

// When one of the assistant's own cards is over (card rules, rule 3: "a card over is gone everywhere at once"), the
// manager says so in one way, resolveCard, naming the card: a plan waiting for Start, a to-do's decision
// (assistantwire.TodoAskCardID), or a failed start's push (taskFailedCardID). The hub then takes it off every client.

// taskFailedCardID names to-do id's failed-start push (notifyTaskFailed): it is over once the task is started again.
func taskFailedCardID(id string) string {
	if id == "" {
		return ""
	}
	return "task-failed:" + id
}

// resolveCard tells the hub card id is over and forgets its ledger tombstone.
func (s *Service) resolveCard(id string) {
	if id == "" {
		return
	}
	s.cards.ForgetSettled(s.cardStore(), "card:"+id, s.logf)
	if s.hub == nil {
		return
	}
	if err := s.hub.Tell(assistantwire.EventFleetResolved, assistantwire.FleetResolved{ID: assistantwire.FleetResolvedID(id)}); err != nil {
		s.logf("card %s over: %v", id, err)
	}
}
