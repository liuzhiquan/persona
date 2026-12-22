package memorydream

import (
	"github.com/nwverse/persona/server/internal/assistant/conversationhistory"
	"github.com/nwverse/persona/server/internal/proto"
)

// UserText is the text the owner typed in item it, as the conversation history reads it; false for anything else
// (tools, notices, injected context, relayed and automated messages).
func UserText(it proto.Item) (string, bool) {
	msg, ok := conversationhistory.Message(it)
	if !ok {
		return "", false
	}
	return msg.Text, true
}
