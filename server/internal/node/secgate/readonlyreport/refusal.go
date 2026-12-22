package readonlyreport

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/nwverse/persona/server/internal/rpc"
)

const ChannelCode = "readonly_report_channel"

// ChannelRefusal builds the not-delivered refusal for a failed prepared reporting channel.
func ChannelRefusal(message string) error {
	b, _ := json.Marshal(map[string]any{"reason": "prepared_channel_unavailable", "delivered": "none"})
	return &rpc.Error{Code: ChannelCode, Message: "Codex read-only reporting channel: " + message, Data: b}
}

// Refusal wraps a prepared-channel error when a reporting token was requested.
func Refusal(reportToken string, err error) error {
	if reportToken == "" {
		return err
	}
	return ChannelRefusal(err.Error())
}

// OptionalRefusal refuses a failed optional prepared-channel property when reporting was requested.
func OptionalRefusal(reportToken, message string) error {
	if reportToken == "" {
		return nil
	}
	return ChannelRefusal(message)
}

// VerifyPreparedStatus asks the app-server owning thread to prove persona_reports is loaded and exposes the allowed tools.
func VerifyPreparedStatus(ctx context.Context, thread string, call func(context.Context, string, any, any) error, notFound func(error) bool) error {
	var reply PreparedStatusReply
	err := call(ctx, "mcpServerStatus/list", map[string]any{"threadId": thread, "serverName": ServerName}, &reply)
	if err != nil {
		if notFound != nil && notFound(err) {
			return fmt.Errorf("this app-server does not support mcpServerStatus/list to verify the persona_reports channel: %w", err)
		}
		return fmt.Errorf("verify persona_reports channel: %w", err)
	}
	return reply.Check()
}
