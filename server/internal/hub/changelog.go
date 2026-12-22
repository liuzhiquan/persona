package hub

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/buswire"
	"github.com/nwverse/persona/server/internal/changelogwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/update"
)

const changelogModelChanges = 80

type hubChangelog struct {
	history   update.DeploymentFiles
	summaries update.ChangelogSummaryCache
}

func (h *Hub) changelogRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /api/v1/hub/changelog", h.getChangelog)
	api.HandleFunc("GET /api/v1/hub/changelog/settings", h.changelogSettings)
	api.HandleFunc("PUT /api/v1/hub/changelog/settings", h.changelogSettings)
}

func changelogAllowed(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if p := principalOf(r.Context()); p.Role == roleFull && p.Extension == "" {
		return true
	}
	writeErr(w, http.StatusForbidden, i18n.Err("http-status.forbidden"))
	return false
}

func (h *Hub) getChangelog(w http.ResponseWriter, r *http.Request) {
	if !changelogAllowed(w, r) {
		return
	}
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), 250*time.Millisecond)
	defer cancel()
	auto, err := h.changelogAutoPopup(ctx)
	var popup changelogwire.SettingState
	if err == nil {
		popup = changelogwire.SettingStateFor(auto)
	}
	locale := i18n.Resolve(q.Get("lang")).Or(h.requestLang(r))
	out := changelogwire.Response{
		HeadSHA: update.DeployedHead(h.version, h.build.Commit), Locale: string(locale),
		AutoPopupEnabled: auto, SummaryStatus: changelogwire.Empty, Truncated: true,
		Highlights: []changelogwire.Highlight{}, Changes: []changelogwire.Change{},
	}
	if history := h.changelog.history.For(out.HeadSHA, update.DeployedCommitPaths(h.cfg.dir)); history != nil {
		out.HeadSHA = history.Head()
		out.SinceSHA, out.Changes, out.Truncated = history.ChangesSince(q.Get("since"))
	}
	if len(out.Changes) > 0 {
		out.HasUserFacingChanges, out.SummaryStatus = true, changelogwire.Fallback
		path := update.ChangelogSummaryPath(h.cfg.dir, out.SinceSHA, out.HeadSHA, locale)
		count := min(len(out.Changes), changelogModelChanges)
		changes := out.Changes[:count]
		var draft assistantwire.ChangelogSummaryDraft
		draft, out.SummaryPending = h.changelog.summaries.Lookup(path, count, r.Method == http.MethodGet, h.deployCtx,
			func(ctx context.Context) (assistantwire.ChangelogSummaryDraft, error) {
				return h.summarizeChangelog(ctx, locale, changes)
			})
		if len(draft.Highlights) > 0 {
			out.SummaryStatus = changelogwire.Cached
			out.Highlights = h.changelogHighlights(ctx, draft, out.Changes, popup)
		}
	}
	writeJSON(w, out)
}

func (h *Hub) summarizeChangelog(ctx context.Context, lang i18n.Lang, changes []changelogwire.Change) (assistantwire.ChangelogSummaryDraft, error) {
	input := assistantwire.ChangelogSummaryInput{Locale: string(lang), Settings: h.changelogCatalog(ctx)}
	for _, c := range changes {
		title := []rune(c.Title)
		input.Changes = append(input.Changes, assistantwire.ChangelogSummaryChange{
			Kind: c.Kind, Title: string(title[:min(len(title), 240)]), PRNumber: c.PRNumber,
		})
	}
	return buswire.Call(ctx, h.managerCaller(h.defaultOwner(ctx)), assistantwire.ChangelogSummaryMethod, input)
}

func (h *Hub) changelogHighlights(ctx context.Context, draft assistantwire.ChangelogSummaryDraft, changes []changelogwire.Change, popup changelogwire.SettingState) []changelogwire.Highlight {
	prs := make(map[int]string)
	for _, c := range changes {
		if c.PRNumber > 0 {
			prs[c.PRNumber] = c.PRURL
		}
	}
	out := make([]changelogwire.Highlight, 0, len(draft.Highlights))
	actions := make(map[string]*changelogwire.TryIt)
	for _, candidate := range draft.Highlights {
		action, checked := actions[candidate.SettingKey]
		if !checked {
			action = h.changelogSettingAction(ctx, candidate.SettingKey, popup)
			actions[candidate.SettingKey] = action
		}
		highlight := changelogwire.Highlight{
			Title: strings.TrimSpace(candidate.Title), Description: strings.TrimSpace(candidate.Description),
			TryIt: action,
		}
		if pr := prs[candidate.PRNumber]; pr != "" {
			highlight.PRNumber, highlight.PRURL = candidate.PRNumber, pr
		}
		out = append(out, highlight)
	}
	return out
}

const changelogAutoPopupKey = "hub.changelog_auto_popup"

func (h *Hub) changelogAutoPopup(ctx context.Context) (bool, error) {
	if h.store == nil {
		return false, errors.New("hub settings unavailable")
	}
	var enabled bool
	found, err := h.store.Setting(ctx, changelogAutoPopupKey, &enabled)
	return err == nil && (!found || enabled), err
}

func (h *Hub) changelogSettings(w http.ResponseWriter, r *http.Request) {
	if !changelogAllowed(w, r) {
		return
	}
	if r.Method != http.MethodPut {
		enabled, err := h.changelogAutoPopup(r.Context())
		if err != nil {
			writeErr(w, http.StatusServiceUnavailable, i18n.Err("http-status.unavailable"))
			return
		}
		writeJSON(w, changelogwire.Preference{AutoPopupEnabled: enabled})
		return
	}
	var body struct {
		AutoPopupEnabled *bool `json:"auto_popup_enabled"`
	}
	if err := decodeJSONBody(w, r, &body, 4<<10); err != nil || body.AutoPopupEnabled == nil {
		writeBodyErr(w, err, i18n.Err("http-status.bad_request"))
		return
	}
	if h.store == nil || h.store.PutSetting(r.Context(), changelogAutoPopupKey, *body.AutoPopupEnabled) != nil {
		writeErr(w, http.StatusServiceUnavailable, i18n.Err("http-status.unavailable"))
		return
	}
	writeJSON(w, changelogwire.Preference{AutoPopupEnabled: *body.AutoPopupEnabled})
}

type changelogSetting struct {
	key, description, path string
	action                 changelogwire.Action
	readLocal              func(*Hub, context.Context) (bool, error)
}

// Every entry pairs an existing Settings v2 location with a server-owned key. Only reviewed Hub boolean
// preferences with no external side effects have a direct toggle. Keep new entries on the Settings page by default.
var changelogSettingsCatalog = []changelogSetting{
	{readSettingsKey, "Leave conversations unread until you mark them as read", "/settings/hub#read-group", changelogwire.Toggle, (*Hub).manualRead},
	{changelogAutoPopupKey, "Automatically show what's new after a Hub upgrade", "/settings/hub#hub-version", changelogwire.Toggle, (*Hub).changelogAutoPopup},
	{assistantwire.OrchestrationPolicySettingKey, "Choose how independently the assistant can orchestrate work", "/settings/automation#orchestration-policy", changelogwire.OpenSettings, nil},
	{assistantwire.AgentCommunicationSettingKey, "Allow owner-confirmed grants for agents to communicate", "/settings/safety#outbound-messages", changelogwire.OpenSettings, nil},
	{assistantwire.StandingAuthSettingKey, "Review grants for computers, directories and outward messages", "/settings/safety#standing-authorizations", changelogwire.OpenSettings, nil},
}

func (h *Hub) changelogCatalog(ctx context.Context) []assistantwire.ChangelogSummarySetting {
	items := make([]assistantwire.ChangelogSummarySetting, 0, len(changelogSettingsCatalog))
	for _, setting := range changelogSettingsCatalog {
		item := assistantwire.ChangelogSummarySetting{Key: setting.key, Description: setting.description, SettingsPath: setting.path}
		if setting.readLocal != nil && h.store != nil {
			if enabled, err := setting.readLocal(h, ctx); err == nil {
				item.Enabled = changelogwire.SettingStateFor(enabled)
			}
		}
		items = append(items, item)
	}
	return items
}

func (h *Hub) changelogSettingAction(ctx context.Context, key string, popup changelogwire.SettingState) *changelogwire.TryIt {
	for _, setting := range changelogSettingsCatalog {
		if setting.key != key {
			continue
		}
		out := &changelogwire.TryIt{Action: setting.action, SettingKey: setting.key, SettingsPath: setting.path}
		switch setting.action {
		case changelogwire.OpenSettings:
			return out
		case changelogwire.Toggle:
			if key == changelogAutoPopupKey {
				if popup == changelogwire.SettingStateUnset {
					return nil
				}
				out.Enabled = popup
				return out
			}
			if setting.readLocal != nil && h.store != nil {
				if enabled, err := setting.readLocal(h, ctx); err == nil {
					out.Enabled = changelogwire.SettingStateFor(enabled)
					return out
				}
			}
		}
		return nil
	}
	return nil
}
