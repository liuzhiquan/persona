package hub

import (
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
)

const (
	apnsMaxAlert        = pushburst.APNSMaxAlert
	decideCategory      = pushburst.DecideCategory
	decideOpenCategory  = pushburst.DecideOpenCategory
	decideAlertShortest = pushburst.DecideAlertShortest
)

func interactionPayloadIn(l i18n.Lang, ix proto.Interaction, machine string) map[string]any {
	return pushburst.InteractionPayloadIn(l, ix, machine)
}

func interactionPayloadAt(l i18n.Lang, ix proto.Interaction, machine, level string) map[string]any {
	return pushburst.InteractionPayloadAt(l, ix, machine, level)
}

func askRev(q proto.Question) string { return pushburst.AskRev(q) }

func elicitationAlertBody(l i18n.Lang, ix proto.Interaction) string {
	return pushburst.ElicitationAlertBody(l, ix)
}

func donePayloadIn(l i18n.Lang, machineID, machine, sessionID, title, text string) map[string]any {
	return pushburst.DonePayloadIn(l, machineID, machine, sessionID, title, text)
}

func decidePayloadIn(owner, machineID, machine, sessionID, title, text string, todo assistantwire.NotifyTodo) map[string]any {
	return pushburst.DecidePayloadIn(owner, machineID, machine, sessionID, title, text, todo)
}

func cleanAlert(payload map[string]any) map[string]any { return pushburst.CleanAlert(payload) }

func askQuestion(ix proto.Interaction) (proto.Question, bool) {
	return pushburst.AskQuestion(ix)
}
