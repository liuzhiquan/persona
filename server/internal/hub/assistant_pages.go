package hub

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// featureAssistantPages: the default manager keeps the assistant's pages (Dashboards, #15017,
// docs/assistant/dashboards.md): the reserved extension -pages among the extensions' places and pages, the dashboards
// switch of GET/PUT /api/v1/assistant and the assistant_pages event. Its routes are the extensions' and the
// assistant's, which go to the default manager, so its hello alone decides, as for assistant_search; an extension's
// report cannot add the feature (features).
const featureAssistantPages = assistantwire.CapabilityAssistantPages

// assistantPagesFeatures is the feature while the default manager is connected and named the capability in its hello
// (the switch on or off); nothing otherwise, so the apps show no Dashboards switch to an older manager.
func (h *Hub) assistantPagesFeatures() []string {
	if !h.defaultManagerNames(assistantwire.CapabilityAssistantPages) {
		return nil
	}
	return []string{featureAssistantPages}
}

// featureAssistantSearch: the default manager answers GET /api/v1/assistant/search, the chats found by what was said in
// them (#6282, docs/protocol/protocol.md "Assistant chat search"). The route goes to it, so its hello alone decides, as
// for recording_day; an extension's report cannot add the feature (features).
const featureAssistantSearch = assistantwire.CapabilityAssistantSearch

// assistantSearchFeatures is the feature while the default manager is connected and named the capability in its hello;
// nothing otherwise, so the apps keep filtering titles and last messages with an older manager.
func (h *Hub) assistantSearchFeatures() []string {
	if !h.defaultManagerNames(assistantwire.CapabilityAssistantSearch) {
		return nil
	}
	return []string{featureAssistantSearch}
}

// Search is an aggregate reply, not a single conversation route. The manager
// filters before serializing; a deletion can still win while that reply travels
// over the bus. Refuse that stale reply rather than invent new aggregate counts.
func (h *Hub) writeAssistantSearchReply(w http.ResponseWriter, r *http.Request, manager string, res assistantwire.HTTPResponse) bool {
	isKeyword := r.Method == http.MethodGet && r.URL.Path == "/api/v1/assistant/search"
	isAiSearch := r.Method == http.MethodPost && r.URL.Path == assistantwire.AiSearchPath
	if (!isKeyword && !isAiSearch) || res.Status != http.StatusOK {
		return false
	}
	type refItem struct {
		Machine string `json:"machine_id"`
		ID      string `json:"session_id"`
	}
	var refs []refItem
	if isKeyword {
		var answer struct {
			Results []refItem `json:"results"`
		}
		if json.Unmarshal(res.Body, &answer) != nil {
			writeErr(w, http.StatusBadGateway, errors.New("invalid assistant search response"))
			return true
		}
		refs = answer.Results
	} else {
		var answer struct {
			Matches []refItem `json:"matches"`
		}
		if json.Unmarshal(res.Body, &answer) != nil {
			writeErr(w, http.StatusBadGateway, errors.New("invalid assistant search response"))
			return true
		}
		refs = answer.Matches
	}
	targets := map[[2]string]*Machine{}
	changed := false
	for _, result := range refs {
		if result.Machine == "" || result.ID == "" {
			if isKeyword {
				writeErr(w, http.StatusBadGateway, errors.New("invalid assistant search response"))
				return true
			}
			continue
		}
		m := h.localMachine(result.Machine)
		if m == nil || h.machineOwner(m.cfg.ID) != manager {
			if isKeyword {
				writeErr(w, http.StatusBadGateway, errors.New("invalid assistant search response"))
				return true
			}
			continue
		}
		targets[[2]string{m.cfg.ID, result.ID}] = m
	}
	keys := make([][2]string, 0, len(targets))
	for key := range targets {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i][0] != keys[j][0] {
			return keys[i][0] < keys[j][0]
		}
		return keys[i][1] < keys[j][1]
	})
	body := res.Body
	func() {
		for _, key := range keys {
			defer targets[key].lockConversationResponse(key[1])()
		}
		for _, key := range keys {
			if targets[key].conversationDeleted(key[1]) {
				changed = true
			}
		}
		status := res.Status
		if changed {
			status = http.StatusConflict
			body, _ = json.Marshal(apierr.LocalizedBody(status, "search_changed", i18n.Err("assistant-search.changed"), i18n.OfWriter(w)))
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
		} else {
			for key, values := range res.CanonicalHeader() {
				if !hopHeaders[key] {
					w.Header()[key] = values
				}
			}
		}
		w.WriteHeader(status)
	}()
	// Already-committed bodies can finish; slow readers hold no session fence.
	_, _ = w.Write(body)
	return true
}

const featureSnapshotPages = "ws_snapshot_pages_v1"
const socketFrameBytes = 4 << 20

func (c *client) boundedSocketFrame(frame []byte) []byte {
	if len(frame) <= socketFrameBytes || !c.urlFeatures[featureSnapshotPages] {
		return frame
	}
	var meta struct {
		Type      string            `json:"type"`
		MachineID wireids.MachineID `json:"machine_id"`
		SessionID wireids.SessionID `json:"session_id"`
		EventSeq  int64             `json:"event_seq"`
	}
	hint := proto.NewSocketRecoveryHint(proto.SocketFrameUnavailable)
	if err := json.Unmarshal(frame, &meta); err == nil {
		hint.Code = proto.SocketRecoveryCodeFor(meta.Type)
		if meta.MachineID != "" && len(meta.MachineID) <= 1024 {
			hint.MachineID = meta.MachineID
			if len(meta.SessionID) <= 4096 {
				hint.SessionID = meta.SessionID
			}
		}
		if meta.EventSeq > 0 {
			hint.EventSeq = meta.EventSeq
		}
	}
	encoded, _ := json.Marshal(hint)
	return encoded
}
