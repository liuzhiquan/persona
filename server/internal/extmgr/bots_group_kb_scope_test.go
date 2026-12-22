package extmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistantwire"
)

func TestGroupAccessKBScopePolicyAndTurn(t *testing.T) {
	needsLarkModule(t)
	w := newBotWorld(t)
	w.pair(t)

	// 1. Legacy data without kb_scope: fail-closed (off), no kb_* tools in guest turn.
	rev := w.allowEveryone(t, 0, topicChat, 20)
	var scope assistantwire.FeishuGroupKBScope
	raw, err := w.h.feishuCall(context.Background(), assistantwire.FeishuGroupKBScopeGet, []byte(fmt.Sprintf(`{"chat_id":%q}`, topicChat)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(raw)
	_ = json.Unmarshal(b, &scope)
	if scope.Active() {
		t.Fatalf("legacy allowed chat without kb_scope must be inactive, got %+v", scope)
	}
	turn0 := w.takeGuest(t, "om_kb0", "ou_s", "hello", topicChat, "omt_0")
	w.h.finishGuest(string(turn0.ID), "posted")
	if slices.Contains(turn0.Tools, "kb_search") || turn0.KBScopeHash != "" {
		t.Fatalf("guest turn without kb_scope leaked kb tools or hash: %+v", turn0)
	}

	// 2. Enabled=true with empty lists is fail-closed (never "empty means all").
	code, out := w.groupPut(t, fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"kb_scope":{"enabled":true}}]}}`, rev, topicChat))
	if code != 200 {
		t.Fatalf("put empty enabled scope: %d %v", code, out)
	}
	rev = int(out["revision"].(float64))
	raw, err = w.h.feishuCall(context.Background(), assistantwire.FeishuGroupKBScopeGet, []byte(fmt.Sprintf(`{"chat_id":%q}`, topicChat)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(raw)
	scope = assistantwire.FeishuGroupKBScope{}
	_ = json.Unmarshal(b, &scope)
	if scope.Active() {
		t.Fatalf("empty enabled kb_scope must be fail-closed, got %+v", scope)
	}
	turnEmpty := w.takeGuest(t, "om_kb_empty", "ou_s", "hello", topicChat, "omt_empty")
	w.h.finishGuest(string(turnEmpty.ID), "posted")
	if slices.Contains(turnEmpty.Tools, "kb_search") || turnEmpty.KBScopeHash != "" {
		t.Fatalf("empty enabled kb_scope leaked kb tools: %+v", turnEmpty)
	}

	// 3. Validation rejects traversal, empty strings, cap > 30, and blocked_chats kb_scope.
	tooMany := make([]string, 31)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("proj-%d", i)
	}
	tooManyJSON, _ := json.Marshal(tooMany)
	for _, bad := range []string{
		fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"kb_scope":{"enabled":true,"projects":["../secret"]}}]}}`, rev, topicChat),
		fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"kb_scope":{"enabled":true,"projects":["a/b"]}}]}}`, rev, topicChat),
		fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"kb_scope":{"enabled":true,"projects":[""]}}]}}`, rev, topicChat),
		fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"kb_scope":{"enabled":true,"topics":["bad slug"]}}]}}`, rev, topicChat),
		fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"kb_scope":{"enabled":true,"tags":["a\\b"]}}]}}`, rev, topicChat),
		fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"kb_scope":{"enabled":true,"projects":%s}}]}}`, rev, topicChat, tooManyJSON),
		fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","blocked_chats":[{"chat_id":"oc_block","kb_scope":{"enabled":true,"projects":["alpha"]}}]}}`, rev),
	} {
		if c, body := w.groupPut(t, bad); c != 400 {
			t.Fatalf("expected 400 for bad kb_scope %s, got %d %v", bad, c, body)
		}
	}

	// 4. Valid kb_scope normalizes & deduplicates, records kb_scopes in audit, grants kb_search/kb_list/kb_get + scope hash, and rotates hash on change.
	st := w.h.store.(*botStore)
	st.takeAudit()
	code, out = w.groupPut(t, fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"name":"Oncall","kb_scope":{"enabled":true,"projects":[" alpha ","alpha"],"topics":[" release-faq "],"tags":[" oncall-public ","oncall-public"]}}]}}`, rev, topicChat))
	if code != 200 {
		t.Fatalf("put valid scope: %d %v", code, out)
	}
	auditRows := rowsWith(st.takeAudit(), auditBotGroupPolicy)
	if len(auditRows) != 1 {
		t.Fatalf("expected 1 audit row, got %d", len(auditRows))
	}
	auditJSON, _ := json.Marshal(auditRows[0].Detail)
	if !strings.Contains(string(auditJSON), `"kb_scopes"`) || !strings.Contains(string(auditJSON), `"alpha"`) || !strings.Contains(string(auditJSON), `"release-faq"`) {
		t.Fatalf("audit record missing kb_scopes detail: %s", auditJSON)
	}
	rev = int(out["revision"].(float64))
	raw, err = w.h.feishuCall(context.Background(), assistantwire.FeishuGroupKBScopeGet, []byte(fmt.Sprintf(`{"chat_id":%q}`, topicChat)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(raw)
	scope = assistantwire.FeishuGroupKBScope{}
	_ = json.Unmarshal(b, &scope)
	if !scope.Active() || !slices.Equal(scope.Projects, []string{"alpha"}) || !slices.Equal(scope.Topics, []string{"release-faq"}) || !slices.Equal(scope.Tags, []string{"oncall-public"}) {
		t.Fatalf("normalized scope = %+v", scope)
	}
	// Identical PUT keeps the same revision (groupAccessEqual deep-compares kb_scope).
	code, sameOut := w.groupPut(t, fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"name":"Oncall","kb_scope":{"enabled":true,"projects":["alpha"],"topics":["release-faq"],"tags":["oncall-public"]}}]}}`, rev, topicChat))
	if code != 200 || int(sameOut["revision"].(float64)) != rev {
		t.Fatalf("no-op put changed revision: %d %v (want rev %d)", code, sameOut, rev)
	}
	turn1 := w.takeGuest(t, "om_kb1", "ou_s", "check alpha", topicChat, "omt_1")
	w.h.finishGuest(string(turn1.ID), "posted")
	for _, want := range []string{"kb_search", "kb_list", "kb_get"} {
		if !slices.Contains(turn1.Tools, want) {
			t.Fatalf("turn missing %s: %v", want, turn1.Tools)
		}
	}
	if strings.TrimSpace(turn1.KBScopeHash) == "" {
		t.Fatalf("turn missing KBScopeHash: %+v", turn1)
	}

	// Changing kb_scope updates KBScopeHash so guest session rotates on next turn.
	code, out = w.groupPut(t, fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","allowed_chats":[{"chat_id":%q,"name":"Oncall","kb_scope":{"enabled":true,"projects":["beta"]}}]}}`, rev, topicChat))
	if code != 200 {
		t.Fatalf("put updated scope: %d %v", code, out)
	}
	rev = int(out["revision"].(float64))
	turn2 := w.takeGuest(t, "om_kb2", "ou_s", "check beta", topicChat, "omt_2")
	w.h.finishGuest(string(turn2.ID), "posted")
	if turn2.KBScopeHash == "" || turn2.KBScopeHash == turn1.KBScopeHash {
		t.Fatalf("KBScopeHash did not change after scope update: before=%q after=%q", turn1.KBScopeHash, turn2.KBScopeHash)
	}

	// 5. Omitting kb_scope in a later PUT (e.g. older Apple client) preserves the stored kb_scope.
	code, out = w.groupPut(t, fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","per_chat_hourly":40,"allowed_chats":[{"chat_id":%q,"name":"Oncall"}]}}`, rev, topicChat))
	if code != 200 {
		t.Fatalf("put without kb_scope: %d %v", code, out)
	}
	rev = int(out["revision"].(float64))
	raw, err = w.h.feishuCall(context.Background(), assistantwire.FeishuGroupKBScopeGet, []byte(fmt.Sprintf(`{"chat_id":%q}`, topicChat)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(raw)
	scope = assistantwire.FeishuGroupKBScope{}
	_ = json.Unmarshal(b, &scope)
	if !scope.Active() || !slices.Equal(scope.Projects, []string{"beta"}) {
		t.Fatalf("omitting kb_scope cleared stored scope: %+v", scope)
	}

	// 6. Explicitly sending an empty kb_scope ({}) clears the stored scope.
	code, out = w.groupPut(t, fmt.Sprintf(`{"revision":%d,"policy":{"mode":"everyone_in_allowed_chats","per_chat_hourly":40,"allowed_chats":[{"chat_id":%q,"name":"Oncall","kb_scope":{}}]}}`, rev, topicChat))
	if code != 200 {
		t.Fatalf("put explicit empty kb_scope: %d %v", code, out)
	}
	raw, err = w.h.feishuCall(context.Background(), assistantwire.FeishuGroupKBScopeGet, []byte(fmt.Sprintf(`{"chat_id":%q}`, topicChat)))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(raw)
	scope = assistantwire.FeishuGroupKBScope{}
	_ = json.Unmarshal(b, &scope)
	if scope.Active() {
		t.Fatalf("explicit empty kb_scope did not clear stored scope: %+v", scope)
	}
}
