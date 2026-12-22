package integration_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistant/inboxcontext"
)

func TestInboxRuleTier(t *testing.T) {
	cases := []struct {
		it   assistant.InboxItem
		want string
	}{
		{assistant.InboxItem{Kind: assistant.KindDM}, assistant.TierAction},
		{assistant.InboxItem{Kind: assistant.KindMention}, assistant.TierFYI},                                                         // no Lark block: not known to be an @me
		{assistant.InboxItem{Kind: assistant.KindMention, Lark: &assistant.InboxLark{}}, assistant.TierFYI},                           // neither flag set
		{assistant.InboxItem{Kind: assistant.KindMention, Lark: &assistant.InboxLark{AtAll: true}}, assistant.TierFYI},                // only @all: an announcement
		{assistant.InboxItem{Kind: assistant.KindMention, Lark: &assistant.InboxLark{AtMe: true}}, assistant.TierAction},              // @me alone
		{assistant.InboxItem{Kind: assistant.KindMention, Lark: &assistant.InboxLark{AtAll: true, AtMe: true}}, assistant.TierAction}, // @me as well
		{assistant.InboxItem{Kind: assistant.KindGroup}, assistant.TierFYI},
		{assistant.InboxItem{Kind: assistant.KindBot}, assistant.TierNoise},
		{assistant.InboxItem{Kind: assistant.KindDoc}, assistant.TierFYI},                                                 // no Doc block: not known to mention the user
		{assistant.InboxItem{Kind: assistant.KindDoc, Doc: &assistant.InboxDoc{Notice: "mention"}}, assistant.TierAction}, // someone @ed the user in the document
		{assistant.InboxItem{Kind: assistant.KindDoc, Doc: &assistant.InboxDoc{Notice: "comment"}}, assistant.TierFYI},    // a new comment, not addressed to the user
		{assistant.InboxItem{Kind: assistant.KindDoc, Doc: &assistant.InboxDoc{Notice: "reply"}}, assistant.TierFYI},      // a reply in a thread the user joined
		{assistant.InboxItem{Kind: assistant.KindDoc, Doc: &assistant.InboxDoc{Notice: "share"}}, assistant.TierFYI},      // shared with the user
		{assistant.InboxItem{Kind: assistant.KindDoc, Doc: &assistant.InboxDoc{}}, assistant.TierFYI},                     // unlabeled notice
		{assistant.InboxItem{Kind: assistant.KindMail, Mail: &assistant.InboxMail{Direct: true}}, assistant.TierFYI},
		{assistant.InboxItem{Kind: assistant.KindMail, Mail: &assistant.InboxMail{}}, assistant.TierNoise},
	}
	for i, c := range cases {
		docNotice, momentNotice := "", ""
		if c.it.Doc != nil {
			docNotice = c.it.Doc.Notice
		}
		if c.it.Moment != nil {
			momentNotice = c.it.Moment.Notice
		}
		larkAtMe := c.it.Lark != nil && c.it.Lark.AtMe
		mailDirect := c.it.Mail != nil && c.it.Mail.Direct
		got := inboxcontext.RuleTier(c.it.Connector != nil, "", false, false,
			c.it.Kind, larkAtMe, docNotice, momentNotice, mailDirect)
		if got != c.want {
			t.Errorf("%d: %q, want %q", i, got, c.want)
		}
	}
}
