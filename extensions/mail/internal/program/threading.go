package program

import (
	gomail "github.com/emersion/go-message/mail"

	portable "github.com/nwverse/persona-extensions/extensions/mail/internal/mail"
)

func msgIDs(h gomail.Header, key string) []string { return portable.MsgIDs(h, key) }
func parseMsgIDTokens(s string) []string          { return portable.ParseMsgIDTokens(s) }
