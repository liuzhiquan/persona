package imessage

import (
	"context"
	"strings"
	"testing"
)

// Verification codes must be masked on the full text before the 80-rune preview or 40-rune reply cut. Otherwise a
// keyword after the boundary is lost and only part of the code survives, so MaskCodes cannot recognize it.
func TestTruncatedPreviewAndReplyMaskCodes(t *testing.T) {
	ctx := context.Background()

	replyTailKeyword := "Use 847291 right away and do not share this verification code with anyone"
	replySplitDigits := "Your login verification code is here: 918273 valid for five minutes"
	previewTailKeyword := "Use 736192 to complete sign-in within five minutes and never share this one-time verification code"
	previewSplitDigits := "Please confirm your account sign-in using this temporary verification code -> 524819 expires soon"
	groupPrefixPush := "Use 619042 to finish sign-in within five minutes; never share this security code"

	t.Run("reply_keyword_after_truncation", func(t *testing.T) {
		r := multiChatFixture(t)
		modifyMultiChatFixture(t, r, `UPDATE message SET text = '`+replyTailKeyword+`' WHERE ROWID = 3;`)

		changes, err := r.Changes(ctx, "2", 4, fixtureSince, KeepContacts)
		if err != nil {
			t.Fatalf("Changes: %v", err)
		}
		if len(changes.Batches) != 1 || len(changes.Batches[0].Messages) < 2 {
			t.Fatalf("unexpected changes: %+v", changes)
		}
		gotChangeReply := changes.Batches[0].Messages[1].ReplyTo
		if strings.Contains(gotChangeReply, "847291") || !strings.Contains(gotChangeReply, "••••") {
			t.Errorf("Changes ReplyTo leaked unmasked code: %q", gotChangeReply)
		}

		conv := convID("person:+15550100")
		keptMsgs, err := r.Messages(ctx, conv, 50, "", KeepContacts)
		if err != nil {
			t.Fatalf("Messages(KeepContacts): %v", err)
		}
		gotKeptReply := keptMsgs.Messages[3].ReplyTo
		if strings.Contains(gotKeptReply, "847291") || !strings.Contains(gotKeptReply, "••••") {
			t.Errorf("Messages(KeepContacts) ReplyTo leaked unmasked code: %q", gotKeptReply)
		}

		appMsgs, err := r.Messages(ctx, conv, 50, "", "")
		if err != nil {
			t.Fatalf("Messages(app): %v", err)
		}
		if !strings.Contains(appMsgs.Messages[3].ReplyTo, "847291") {
			t.Errorf("Messages(app) ReplyTo unexpectedly masked: %q", appMsgs.Messages[3].ReplyTo)
		}
	})

	t.Run("reply_digits_straddling_truncation", func(t *testing.T) {
		r := multiChatFixture(t)
		modifyMultiChatFixture(t, r, `UPDATE message SET text = '`+replySplitDigits+`' WHERE ROWID = 3;`)

		changes, err := r.Changes(ctx, "2", 4, fixtureSince, KeepContacts)
		if err != nil {
			t.Fatalf("Changes: %v", err)
		}
		gotChangeReply := changes.Batches[0].Messages[1].ReplyTo
		if strings.Contains(gotChangeReply, "91") || !strings.Contains(gotChangeReply, "••") {
			t.Errorf("Changes ReplyTo leaked split code digits: %q", gotChangeReply)
		}

		conv := convID("person:+15550100")
		keptMsgs, err := r.Messages(ctx, conv, 50, "", KeepContacts)
		if err != nil {
			t.Fatalf("Messages(KeepContacts): %v", err)
		}
		gotKeptReply := keptMsgs.Messages[3].ReplyTo
		if strings.Contains(gotKeptReply, "91") || !strings.Contains(gotKeptReply, "••") {
			t.Errorf("Messages(KeepContacts) ReplyTo leaked split code digits: %q", gotKeptReply)
		}
	})

	t.Run("preview_truncation_and_group_prefix", func(t *testing.T) {
		r := multiChatFixture(t)
		modifyMultiChatFixture(t, r, `
UPDATE message SET text = '`+previewTailKeyword+`' WHERE ROWID = 9;
UPDATE message SET text = '`+groupPrefixPush+`', item_type = 0, is_from_me = 0, handle_id = 1 WHERE ROWID = 17;
`)

		kept, err := r.Chats(ctx, 50, "", KeepContacts)
		if err != nil {
			t.Fatalf("Chats(KeepContacts): %v", err)
		}
		byName := map[string]string{}
		for _, ch := range kept.Chats {
			byName[ch.Name] = ch.Preview
		}
		if p := byName["张三"]; strings.Contains(p, "736192") || !strings.Contains(p, "••••") {
			t.Errorf("Chats(KeepContacts) DM preview leaked code: %q", p)
		}
		if p := byName["周末徒步"]; strings.Contains(p, "619042") || !strings.Contains(p, "••••") {
			t.Errorf("Chats(KeepContacts) group preview leaked code: %q", p)
		}

		appChats, err := r.Chats(ctx, 50, "", "")
		if err != nil {
			t.Fatalf("Chats(app): %v", err)
		}
		for _, ch := range appChats.Chats {
			if ch.Name == "张三" && !strings.Contains(ch.Preview, "736192") {
				t.Errorf("Chats(app) DM preview unexpectedly masked: %q", ch.Preview)
			}
		}

		modifyMultiChatFixture(t, r, `UPDATE message SET text = '`+previewSplitDigits+`' WHERE ROWID = 9;`)
		keptSplit, err := r.Chats(ctx, 50, "", KeepContacts)
		if err != nil {
			t.Fatalf("Chats(KeepContacts, split): %v", err)
		}
		for _, ch := range keptSplit.Chats {
			if ch.Name == "张三" {
				if strings.Contains(ch.Preview, "52") || !strings.Contains(ch.Preview, "••") {
					t.Errorf("Chats(KeepContacts) preview leaked split code digits: %q", ch.Preview)
				}
			}
		}
	})
}
