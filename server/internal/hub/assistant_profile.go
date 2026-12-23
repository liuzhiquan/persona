package hub

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/buswire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/hub/hubttft"
	"github.com/nwverse/persona/server/internal/hub/publicshare"
	"github.com/nwverse/persona/server/internal/hub/reviewshares/reviewsections"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/wireids"
)

type assistantProfileSaveState struct {
	mu      sync.Mutex
	writeMu sync.Mutex // serializes normal and resumed PutSetting writes
	pending *assistantwire.Profile
	gen     uint64
}

// The assistant's settings are its own (internal/assistant, profile.go): the hub keeps the profile it last reported
// (Snapshot.Profile) for its own features — the model configuration runs the main chat on the assistant's machine, a phone's
// message to the main conversation, the user's time zone, the conversations the nodes keep listing — and asks the
// assistant about its conversations (assistant.start, assistant.send_params, assistant.rename). The Feishu bot and the
// channels are the assistant's own (assistant_channels.go): they do not go by it. Before
// the first report since it started the hub goes by the copy it kept (loadAssistantProfile); with none, by hub.json's
// assistant section: its machine (else the hub's own, else the first), its launcher, no main conversation, the hub's
// own time zone, and nothing said to the nodes about what they keep.

// assistantProfileKey is the hub's own copy of the profile the assistant last reported (the hub writes and reads it,
// the assistant never does): what the hub's features go by after a restart, before the assistant reports again. The
// knowledge base and the plugins start before it connects, and they need the user's time zone. Without it they went by
// the hub's own zone for those seconds (the knowledge base filed itself into the hub's zone and back).
const assistantProfileKey = "hub.assistant_profile"

// loadAssistantProfile takes up the profile the hub kept (assistantProfileKey, its own settings) before the assistant
// reports one. Without one, hub.json's defaults stand until the assistant reports (the hub never reads the
// assistant's own settings: they are the manager's).
func (h *Hub) loadAssistantProfile(ctx context.Context) {
	if h.store == nil {
		return
	}
	var p assistantwire.Profile
	ok, err := h.store.Setting(ctx, assistantProfileKey, &p)
	if err != nil {
		h.logf("assistant: the profile kept: %v", err)
		return
	}
	if !ok {
		return
	}
	a := &h.assistant
	a.mu.Lock()
	if a.profile == nil { // a report that came in meanwhile wins
		a.profile = &p
	}
	a.mu.Unlock()
}

// queueAssistantProfile stages p in snapshot order before the snapshot lock is released.
func (h *Hub) queueAssistantProfile(p *assistantwire.Profile) {
	if h.store == nil {
		return
	}
	cp := *p
	h.assistantProfileSave.mu.Lock()
	h.assistantProfileSave.pending = &cp
	h.assistantProfileSave.gen++
	h.assistantProfileSave.mu.Unlock()
}

func (h *Hub) flushAssistantProfile(ctx context.Context) {
	if h.store == nil {
		return
	}
	h.assistantProfileSave.writeMu.Lock()
	defer h.assistantProfileSave.writeMu.Unlock()
	for {
		h.assistantProfileSave.mu.Lock()
		p := h.assistantProfileSave.pending
		gen := h.assistantProfileSave.gen
		h.assistantProfileSave.pending = nil
		h.assistantProfileSave.mu.Unlock()
		if p == nil {
			return
		}
		if !h.quiesce.beginOrDefer(func() {
			h.assistantProfileSave.mu.Lock()
			if h.assistantProfileSave.gen == gen {
				h.assistantProfileSave.pending = p
			}
			h.assistantProfileSave.mu.Unlock()
		}) {
			return
		}
		wctx := ctx
		var cancel context.CancelFunc
		if wctx == nil || wctx.Err() != nil {
			wctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		}
		if err := h.store.PutSetting(wctx, assistantProfileKey, p); err != nil {
			h.logf("assistant: keep the profile: %v", err)
		}
		if cancel != nil {
			cancel()
		}
		h.quiesce.end()
	}
}

func (h *Hub) resumeAssistantProfile() {
	if h.store == nil {
		return
	}
	h.assistantProfileSave.mu.Lock()
	hasPending := h.assistantProfileSave.pending != nil
	h.assistantProfileSave.mu.Unlock()
	if !hasPending {
		return
	}
	h.nodeWorkers.Add(1)
	go func() {
		defer h.nodeWorkers.Done()
		h.flushAssistantProfile(nil)
	}()
}

// assistantProfile is the assistant's settings as it last reported them (or as the hub kept them from before a
// restart, loadAssistantProfile), else hub.json's defaults.
func (h *Hub) assistantProfile() assistantwire.Profile {
	a := &h.assistant
	a.mu.RLock()
	p := a.profile
	a.mu.RUnlock()
	if p != nil {
		return *p
	}
	return assistantwire.Profile{MachineID: h.defaultAssistantMachine(), Launcher: "claude"}
}

// assistantProfileOf is the selected manager's last reported profile, falling back to the built-in's while it
// has not reported one. A reported profile is used as a whole, including fields the manager left empty.
func (h *Hub) assistantProfileOf(id string) assistantwire.Profile {
	a := h.assistantOf(id)
	a.mu.RLock()
	p := a.profile
	a.mu.RUnlock()
	if p != nil {
		return *p
	}
	return h.assistantProfile()
}

// rosterMainConversation reads the startup hint from this manager's own snapshot state.
// It requires a profile reported in the current hub process.
func (h *Hub) rosterMainConversation(id string) (string, string) {
	a := &h.assistant
	if id != assistantwire.AssistantID {
		h.others.mu.Lock()
		a = h.others.by[id]
		h.others.mu.Unlock()
		if a == nil {
			return "", ""
		}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	p := a.profile
	if !a.profileReported || p == nil || p.Main == "" {
		return "", ""
	}
	machineID := p.MainMachineID
	if machineID == "" {
		machineID = cmp.Or(a.sessions[p.Main].MachineID, p.MachineID)
	}
	if machineID == "" {
		return "", ""
	}
	return p.Main, machineID
}

// isMainOn: session on machine is the assistant's main conversation, as it reported.
func (h *Hub) isMainOn(machine, session string) bool { return h.mainOf(machine, session) }

// defaultAssistantMachine is where the hub would run the assistant: the hub's own machine, else the first one; never a
// computer waiting to be confirmed (machine_trust.go). The manager's manager.json assistant.machine goes over it.
func (h *Hub) defaultAssistantMachine() string {
	machines := slices.DeleteFunc(h.machinesNow(), func(m *Machine) bool { return h.machineUntrusted(m.cfg.ID) })
	for _, m := range machines {
		if m.cfg.Kind == "local" {
			return m.cfg.ID
		}
	}
	if len(machines) > 0 {
		return machines[0].cfg.ID
	}
	return ""
}

// ---- asking the assistant about its conversations ----

// Start asks the assistant to start a conversation (assistant.start).
func (a assistantRemote) Start(ctx context.Context, p assistantwire.StartParams) (*proto.Session, error) {
	res, err := callAssistant(ctx, a, assistantwire.StartMethod, p)
	if err != nil {
		return nil, err
	}
	return &res.Session, nil
}

// SendParams fills params (a message for the assistant's conversation session on machine) with what the assistant
// runs it on (assistant.send_params).
func (a assistantRemote) SendParams(ctx context.Context, machine, session string, params map[string]any) (map[string]any, error) {
	var res struct {
		Params       map[string]any `json:"params"`
		LauncherNote string         `json:"launcher_note"` // the main chat ran on another launcher, and why (#4659)
	}
	sp := assistantwire.SendParams{
		MachineID:      machine,
		SessionID:      session,
		Params:         params,
		Lang:           string(a.h.contextLang(ctx)),
		Human:          personSent(ctx),
		ReplyInput:     legacyAppOwner(ctx),
		OriginDeviceID: wireids.DeviceID(originDeviceID(ctx)),
	}
	if tok := shareTurnTokenOf(ctx); tok != "" {
		if c := devicewire.CallerOf(ctx); c.Kind == devicewire.CallerKindDevice && c.OwnerSubject != "" {
			cc := c
			sp.Caller = &cc
			sp.ShareTurnToken = tok
		}
	}
	err := a.call(ctx, assistantwire.MethodSendParams, sp, &res)
	if err != nil {
		return nil, err
	}
	if res.Params == nil {
		res.Params = map[string]any{}
	}
	if res.LauncherNote != "" {
		res.Params[launcherNoteParam] = res.LauncherNote // taken out again by assistantSend: never sent to the node
	}
	return res.Params, nil
}

// launcherNoteParam carries the manager's launcher_note from SendParams to assistantSend.
const launcherNoteParam = "launcher_note"

// Rename has the assistant rename its conversation session on machine (assistant.rename): for the user, or for
// extension ext ("" for anyone else), whose title the assistant takes as a hint.
func (a assistantRemote) Rename(ctx context.Context, machine, session string, params map[string]any, ext string) (json.RawMessage, error) {
	var out json.RawMessage
	err := a.call(ctx, assistantwire.MethodRename, assistantwire.RenameParams{MachineID: machine, SessionID: session, Params: params,
		Extension: ext}, &out)
	return out, err
}

// assistantSend fills p, a message for the assistant's conversation sid on m, as the assistant runs it. note is the
// manager's word that it runs on another launcher than the one configured (#4659), for the app.
func (h *Hub) assistantSend(ctx context.Context, m *Machine, sid string, p map[string]any) (note string, err error) {
	hubttft.TimingOf(ctx).Mark("params_started", true)
	out, err := h.asstOf(h.sessionOwner(m.cfg.ID, sid)).SendParams(ctx, m.cfg.ID, sid, p)
	hubttft.TimingOf(ctx).Mark("params_done", err == nil)
	if err != nil {
		return "", err
	}
	note, _ = out[launcherNoteParam].(string)
	delete(out, launcherNoteParam)
	clear(p)
	for k, v := range out {
		p[k] = v
	}
	return note, nil
}

// withLauncherNote adds the manager's launcher_note to a delivered send's answer (a JSON object), for the app to show.
func withLauncherNote(status int, body []byte, note string) []byte {
	var out map[string]any
	if note == "" || status != http.StatusOK || json.Unmarshal(body, &out) != nil {
		return body
	}
	if out == nil {
		out = map[string]any{}
	}
	out["launcher_note"] = note
	b, err := json.Marshal(out)
	if err != nil {
		return body
	}
	return append(b, '\n')
}

// writeAssistantErr answers an app's request the assistant could not take: 503 assistant_offline while it is not
// connected, 400 when it says the request is wrong, else as a node call's error.
func writeAssistantErr(w http.ResponseWriter, r *http.Request, err error) {
	var re *rpc.Error
	if errors.As(err, &re) {
		switch re.Code {
		case assistantwire.CodeAssistantOffline:
			writeErrCode(w, http.StatusServiceUnavailable, assistantwire.CodeAssistantOffline, errAssistantOffline)
			return
		case assistantwire.CodeBadRequest:
			writeErr(w, http.StatusBadRequest, errors.New(re.Message))
			return
		case assistantwire.CodeMeetingEnded: // a message into a meeting's room that ended: write in its follow-up
			writeErrCode(w, http.StatusConflict, assistantwire.CodeMeetingEnded, errors.New(re.Message))
			return
		case assistantwire.CodeMachineOffline: // as the hub's own call to that machine would answer
			callErr(w, r, fmt.Errorf("%s: %w", re.Message, errOffline))
			return
		case assistantwire.CodeNodeClosed:
			callErr(w, r, fmt.Errorf("%s: %w", re.Message, rpc.ErrClosed))
			return
		}
	}
	callErr(w, r, err)
}

// renameSession is POST /api/v1/sessions/{mid}/{sid}/rename ({"title", "tab_name"}): the node renames the tab and /
// or the session; an assistant conversation is the assistant's to rename (assistant.rename), told when an extension's
// token asks, whose title is then only a hint.
func (h *Hub) renameSession(w http.ResponseWriter, r *http.Request, m *Machine) {
	p, ok := optionalObject(w, r, 1<<20)
	if !ok {
		return
	}
	sid := r.PathValue("sid")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out := json.RawMessage(`{"ok":true}`)
	owner := h.sessionOwner(m.cfg.ID, sid)
	sess, _ := m.session(sid)
	// Ordinary extension calls keep the existing node authorization boundary.
	// Older managers cannot record ordinary Agent titles; preserve their native path.
	recordAgent := principalOf(r.Context()).Role != roleExtension && h.archiveManagerHas(owner, assistantwire.CapabilityAgentNaming) == http.StatusOK
	if (p["title"] != nil || p["tab_name"] != nil) && (m.isAssistant(sess) || recordAgent) {
		ext := ""
		if pr := principalOf(r.Context()); pr.Role == roleExtension {
			ext = pr.Extension
		}
		res, err := h.asstOf(h.sessionOwner(m.cfg.ID, sid)).Rename(ctx, m.cfg.ID, sid, p, ext)
		if err != nil {
			writeAssistantErr(w, r, err)
			return
		}
		if len(res) > 0 {
			out = res
		}
	} else if p["title"] != nil || p["tab_name"] != nil {
		p["session_id"] = sid
		if err := m.call(ctx, "session.rename", p, &out); err != nil {
			callErr(w, r, err)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(out)
}

// jsonSame: a and b say the same in JSON (a nil profile is not the same as any).
func jsonSame(a, b *assistantwire.Profile) bool {
	if a == nil || b == nil {
		return a == b
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// Hub app.call handlers for settings, notifications, device descriptions, and reviews.

// assistantAppCall answers the app.call methods of this file; false for the others.
func (h *Hub) assistantAppCall(ctx context.Context, from string, p assistantwire.AppCall) (json.RawMessage, bool, error) {
	var out any
	var err error
	switch p.AppID + " " + p.Method {
	case assistantwire.AppSettings + " " + assistantwire.AppSettingsCopyTarget:
		var req assistantwire.SettingsCopyRelay
		if err := json.Unmarshal(p.Params, &req); err != nil {
			return nil, true, err
		}
		out = h.forwardSettingsCopyTarget(ctx, from, req)
	case assistantwire.AppSettings + " " + assistantwire.SettingsListFiltered:
		// Return the hub's own settings unfiltered; the manager applies filtering (settingscatalog, #23437).
		out = assistantwire.SettingsCatalog{Settings: h.selfCatalog()}
	case assistantwire.AppSettings + " " + assistantwire.SettingsList:
		list := h.selfCatalog()
		for _, s := range h.managerSettings(ctx, from) { // the mail accounts, the sources' own rules (the caller's)
			list = append(list, assistantwire.Setting{Key: s.Key, Title: s.Title, About: s.About, Value: s.Value, Actions: s.Actions})
		}
		out = assistantwire.SettingsCatalog{Settings: list}
	case assistantwire.AppNotify + " " + assistantwire.NotifyQuietGet:
		out = map[string]bool{"quiet": h.push.quietNow()}
	case assistantwire.AppNotify + " " + assistantwire.NotifyPushReady:
		out = assistantwire.NotifyPushReadyResult{Enabled: h.pushReady()}
	case assistantwire.AppDevices + " " + assistantwire.DevicesDescribeMethod:
		var req assistantwire.DevicesDescribe
		if err := json.Unmarshal(p.Params, &req); err != nil || len(req.Ids) > devicesDescribeMost {
			return nil, true, fmt.Errorf("devices.describe takes at most %d ids", devicesDescribeMost)
		}
		out, err = h.describeDevices(ctx, req.Ids, time.Now())
	case assistantwire.AppSettings + " " + assistantwire.AgentsDisplayGet:
		owner := h.defaultOwner(ctx)
		if from == owner {
			return json.RawMessage(`{}`), true, nil // the caller owns the settings
		}
		req := assistantwire.HTTPRequest{Method: http.MethodGet, Path: "/api/v1/agents/display-settings"}
		res, err := buswire.Call(ctx, h.managerCaller(owner), assistantwire.HTTPMethod, req)
		if err != nil {
			return nil, true, err
		}
		if res.Status != http.StatusOK {
			return nil, true, fmt.Errorf("Agents display settings returned HTTP %d", res.Status)
		}
		return res.Body, true, nil
	case assistantwire.AppReviews + " " + assistantwire.ReviewsList:
		var req assistantwire.ReviewsListParams
		if len(p.Params) > 0 {
			if err := json.Unmarshal(p.Params, &req); err != nil {
				return nil, true, err
			}
		}
		out, err = h.assistantReviewsList(ctx, from, req)
	case assistantwire.AppReviews + " " + assistantwire.ReviewsGet:
		var req assistantwire.ReviewsGetParams
		if err := json.Unmarshal(p.Params, &req); err != nil || strings.TrimSpace(string(req.ID)) == "" {
			return nil, true, errors.New("reviews.get requires id")
		}
		out, err = h.assistantReviewsGet(ctx, from, req)
	case assistantwire.AppSettings + " " + assistantwire.SettingsDevicePrefTargets:
		out = h.devicePrefTargets()
	case assistantwire.AppSettings + " " + assistantwire.SettingsDevicePref:
		out, err = h.relayDevicePref(ctx, p.Params)
	default:
		return nil, false, nil
	}
	if err != nil {
		return nil, true, busCodedError(err)
	}
	raw, err := json.Marshal(out)
	return raw, true, err
}

// devicesDescribeMost is how many devices one devices.describe names.
const devicesDescribeMost = 16

func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

func (h *Hub) assistantReviewsList(ctx context.Context, from string, req assistantwire.ReviewsListParams) (assistantwire.ReviewsListResult, error) {
	store := h.reviewStore()
	if store == nil {
		return assistantwire.ReviewsListResult{}, errors.New("review store unavailable")
	}
	sourceMachine := strings.TrimSpace(req.SourceMachine)
	sourceSession := strings.TrimSpace(req.SourceSession)
	if sourceMachine != "" && !h.reviewOwnedBy(ctx, from, sourceMachine) {
		return assistantwire.ReviewsListResult{}, noDevice(sourceMachine)
	}
	allowed, excluded, restrict := h.reviewMachineScope(ctx, from)
	snaps, err := store.ListReviewSnapshotsScoped(ctx, sourceMachine, sourceSession, db.ReviewSnapshotListScope{
		AllowedMachines:   allowed,
		ExcludedMachines:  excluded,
		RestrictToAllowed: restrict,
	})
	if err != nil {
		return assistantwire.ReviewsListResult{}, err
	}
	now := time.Now().UTC()
	out := assistantwire.ReviewsListResult{
		Reviews: make([]assistantwire.ReviewShareSummary, 0, len(snaps)),
	}
	for _, s := range snaps {
		if !req.IncludeRevoked && s.RevokedAt != nil {
			continue
		}
		if !h.reviewOwnedBy(ctx, from, s.SourceMachine) {
			continue
		}
		out.Reviews = append(out.Reviews, reviewShareSummaryWire(s, now))
	}
	return out, nil
}

func (h *Hub) assistantReviewsGet(ctx context.Context, from string, req assistantwire.ReviewsGetParams) (assistantwire.ReviewsGetResult, error) {
	store := h.reviewStore()
	if store == nil {
		return assistantwire.ReviewsGetResult{}, errors.New("review store unavailable")
	}
	snap, _, comments, err := store.ReviewSnapshotByID(ctx, strings.TrimSpace(string(req.ID)))
	if err != nil {
		return assistantwire.ReviewsGetResult{}, err
	}
	if !h.reviewOwnedBy(ctx, from, snap.SourceMachine) {
		return assistantwire.ReviewsGetResult{}, db.ErrReviewNotFound
	}
	now := time.Now().UTC()
	sectionTitles := reviewsections.Labels(snap.Markdown)
	enriched := reviewsections.Enrich(comments, snap.Markdown)
	sectionKey := strings.TrimSpace(req.SectionKey)
	wireComments := make([]assistantwire.ReviewShareComment, 0)
	if req.IncludeComments || sectionKey != "" {
		for _, c := range enriched {
			if sectionKey != "" && c.SectionKey != sectionKey {
				continue
			}
			wireComments = append(wireComments, assistantwire.ReviewShareComment{
				ID:                   assistantwire.ReviewShareCommentID(c.ID),
				ParentID:             c.ParentID,
				SectionKey:           c.SectionKey,
				SectionLabel:         c.SectionLabel,
				AuthorName:           c.AuthorName,
				AuthorRole:           assistantwire.ReviewAuthorRole(c.AuthorRole),
				Visibility:           c.Visibility,
				InviteLabel:          c.InviteLabel,
				QuoteText:            c.QuoteText,
				QuoteStart:           c.QuoteStart,
				QuoteEnd:             c.QuoteEnd,
				ResolutionStatus:     assistantwire.ReviewResolutionStatus(c.ResolutionStatus),
				ResolutionNote:       c.ResolutionNote,
				ResolvedBy:           c.ResolvedBy,
				ResolvedAt:           derefTime(c.ResolvedAt),
				ResolvedInSnapshotID: assistantwire.ReviewShareID(c.ResolvedInSnapshotID),
				Body:                 c.Body,
				CreatedAt:            c.CreatedAt,
			})
		}
	}
	events, err := store.ReviewCommentEvents(ctx, snap.ID)
	if err != nil {
		events = nil
	}
	wireEvents := make([]assistantwire.ReviewShareCommentEvent, 0, len(events))
	for _, ev := range events {
		wireEvents = append(wireEvents, assistantwire.ReviewShareCommentEvent{
			ID:            assistantwire.ReviewShareCommentEventID(ev.ID),
			CommentID:     assistantwire.ReviewShareCommentID(ev.CommentID),
			ActorRole:     assistantwire.ReviewAuthorRole(ev.ActorRole),
			ActorName:     ev.ActorName,
			EventKind:     assistantwire.ReviewCommentEventKind(ev.EventKind),
			FromStatus:    assistantwire.ReviewResolutionStatus(ev.FromStatus),
			ToStatus:      assistantwire.ReviewResolutionStatus(ev.ToStatus),
			Note:          ev.Note,
			RefSnapshotID: assistantwire.ReviewShareID(ev.RefSnapshotID),
			RefSessionID:  assistantwire.ReviewShareSessionID(ev.RefSessionID),
			CreatedAt:     ev.CreatedAt,
		})
	}
	return assistantwire.ReviewsGetResult{
		Review:        reviewShareSummaryWire(*snap, now),
		Comments:      wireComments,
		Events:        wireEvents,
		SectionTitles: sectionTitles,
	}, nil
}

func reviewShareSummaryWire(s db.ReviewSnapshot, now time.Time) assistantwire.ReviewShareSummary {
	return assistantwire.ReviewShareSummary{
		ID:                   assistantwire.ReviewShareID(s.ID),
		TokenPreview:         s.TokenPreview,
		Title:                s.Title,
		Status:               publicshare.Status(s, now),
		Locked:               s.Locked,
		HasPasscode:          s.HasPasscode,
		SourceMachine:        s.SourceMachine,
		SourceSession:        s.SourceSession,
		SourceItemID:         assistantwire.ReviewShareSourceItemID(s.SourceItemID),
		SupersedesSnapshotID: assistantwire.ReviewShareID(s.SupersedesSnapshotID),
		CommentCount:         s.CommentCount,
		UnreadCommentCount:   s.UnreadCommentCount,
		OpenCommentCount:     s.OpenCommentCount,
		ResolvedCommentCount: s.ResolvedCommentCount,
		AssetCount:           s.AssetCount,
		ExpiresAt:            derefTime(s.ExpiresAt),
		RevokedAt:            derefTime(s.RevokedAt),
		CreatedAt:            s.CreatedAt,
		UpdatedAt:            s.UpdatedAt,
	}
}

// describeDevices names the owner's active full or read-only signed-in devices matching ids (#21320).
func (h *Hub) describeDevices(ctx context.Context, ids []wireids.DeviceID, now time.Time) (assistantwire.DevicesDescribed, error) {
	out := assistantwire.DevicesDescribed{Devices: []assistantwire.OwnerDevice{}}
	if h.store == nil || len(ids) == 0 {
		return out, nil
	}
	list, err := h.store.DeviceTokens(ctx)
	if err != nil {
		return out, err
	}
	for _, t := range list {
		if !slices.Contains(ids, wireids.DeviceID(t.ID)) || t.RevokedAt != nil || (t.ExpiresAt != nil && !t.ExpiresAt.After(now)) ||
			(t.Role != roleFull && t.Role != roleAnswer) {
			continue
		}
		kind := assistantwire.OwnerDeviceKind(t.Kind)
		if !kind.Valid() {
			kind = assistantwire.OwnerDeviceKindOther
		}
		out.Devices = append(out.Devices, assistantwire.OwnerDevice{ID: wireids.DeviceID(t.ID), Name: t.Name, Kind: kind})
	}
	return out, nil
}

// noDevice is device.call's and app.call's error for a machine the hub does not have.
func noDevice(id string) error { return fmt.Errorf("%w %q", assistantwire.ErrNoDevice, id) }

// This response header is minted by the hub after checking the captured routing target, not by its receiver.
const computerAppsOwnerHeader = "X-Persona-Computer-Apps-Owner"

// computerAppsRoute distinguishes the persisted approvals and the guarded mutation alias from live computer use.
func computerAppsRoute(r *http.Request) (apps, guardedAlias bool) {
	mid := r.PathValue("mid")
	if mid == "" {
		return false, false
	}
	segments := strings.SplitN(r.URL.EscapedPath(), "/", 8)
	if len(segments) < 7 || segments[1] != "api" || segments[2] != "v1" || segments[3] != "machines" || segments[5] != "computer" || segments[6] != "apps" {
		return false, false
	}
	if r.Method == http.MethodGet {
		return len(segments) == 7, false
	}
	if r.Method != http.MethodDelete || len(segments) != 8 || segments[7] == "" {
		return false, false
	}
	return true, strings.HasPrefix(segments[7], "revoke/")
}

// id is the one ownership lookup relayToManager already captured. The same id is checked and relayed, so a move
// cannot redirect a confirmation between those steps. The guarded alias cannot match a legacy receiver's DELETE.
func computerAppsPrecondition(w http.ResponseWriter, r *http.Request, id string) (guarded, alias, ok bool) {
	apps, alias := computerAppsRoute(r)
	expected := r.URL.Query().Get("expected_manager")
	if !apps {
		return false, false, true
	}
	if alias && expected == "" {
		writeErrCode(w, http.StatusPreconditionRequired, "expected_manager_required", i18n.Err("hub-computer_apps.owner_required"))
		return false, alias, false
	}
	if expected != "" && expected != id {
		writeErrCode(w, http.StatusConflict, "machine_owner_changed", i18n.Err("hub-computer_apps.owner_changed"))
		return false, alias, false
	}
	return expected != "", alias, true
}

// readFile is a file for the viewers (node file.read). A node from before #7974 calls every .ts video/mp2t by its
// name, TypeScript too: when a streamed answer says video/mp2t, the hub reads the file's first packets and, when they
// are text, asks again without stream for the text page, so every client shows code whatever its computer's node is.
func (h *Hub) readFile(w http.ResponseWriter, r *http.Request, m *Machine) {
	q := r.URL.Query()
	stream := q.Get("stream") == "1"
	params := map[string]any{"path": q.Get("path"), "cwd": q.Get("cwd"), "offset": atoi(q.Get("offset")), "stream": stream}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var out json.RawMessage
	if err := m.call(ctx, "file.read", params, &out); err != nil {
		callErr(w, r, err)
		return
	}
	if stream && streamedScript(ctx, m, q.Get("cwd"), out) {
		params["stream"] = false
		if err := m.call(ctx, "file.read", params, &out); err != nil {
			callErr(w, r, err)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(out)
}

// streamedScript: a streamed file.read answer typed video/mp2t whose first bytes are text, not a transport stream
// (proto.ScriptOrStream). A file that cannot be read now (or a node without file.chunk) keeps the node's answer.
func streamedScript(ctx context.Context, m *Machine, cwd string, read json.RawMessage) bool {
	var got struct {
		Path     string `json:"path"`
		Mime     string `json:"mime"`
		Stream   bool   `json:"stream"`
		Revision string `json:"revision"`
	}
	if json.Unmarshal(read, &got) != nil || !got.Stream {
		return false
	}
	if t, _, err := mime.ParseMediaType(got.Mime); err != nil || t != proto.MimeTransportStream {
		return false
	}
	var head proto.FileChunk
	p := proto.FileChunkRequest{Path: got.Path, Cwd: cwd, Length: proto.ScriptOrStreamProbe, Revision: got.Revision}
	if err := m.call(ctx, "file.chunk", p, &head); err != nil {
		return false
	}
	return proto.ScriptOrStream(head.Data) == proto.MimeTypeScript
}
