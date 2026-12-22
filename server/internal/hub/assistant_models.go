package hub

import (
	"bytes"
	"context"
	"crypto/rand"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/buswire"
	"github.com/nwverse/persona/server/internal/i18n"
)

func (h *Hub) forwardModelOverrideWrite(w http.ResponseWriter, r *http.Request) {
	h.forwardManagerModelWrite(w, r, assistantwire.CapabilityModelOverrideWrites)
}

// forwardModelSwitchAll relays Switch all models like the override commands: only to the Manager the request names,
// and only when that Manager says it answers it, so a client asking an older Manager gets 404 and hides the entry.
func (h *Hub) forwardModelSwitchAll(w http.ResponseWriter, r *http.Request) {
	h.forwardManagerModelWrite(w, r, assistantwire.CapabilityModelSwitchAll)
}

func (h *Hub) forwardManagerModelWrite(w http.ResponseWriter, r *http.Request, capability string) {
	if !userDeviceWrite(principalOf(r.Context())) && (!legacyAppOwner(r.Context()) || forwardedLocal(r)) {
		writeErr(w, http.StatusForbidden, i18n.Err("http-status.forbidden"))
		return
	}
	header := strings.TrimSpace(r.Header.Get(ManagerHeader))
	if header == "" {
		writeErr(w, http.StatusBadRequest, i18n.Err("assistant-profile.manager_required"))
		return
	}
	if query := strings.TrimSpace(r.URL.Query().Get(ManagerQuery)); query != "" && query != header {
		writeErr(w, http.StatusBadRequest, i18n.Err("assistant-profile.manager_conflict"))
		return
	}
	id, ok := h.owner(w, r, h.byRequest)
	if !ok {
		return
	}
	if h.busConnOf(id) != nil && h.busWithCapability(id, capability) == nil {
		writeErr(w, http.StatusNotFound, i18n.Err("http-status.not_found"))
		return
	}
	h.forwardSend(w, r, id)
}

// The model configuration is the assistant's (docs/assistant/model-config.md "Who owns models"): its records, the providers' keys, every
// model call, the routes of Settings › Model providers / Models and "New agent"'s pickers (assistantwire.Routes, relayed). The
// hub hands over what hub.json says about models (the hello) and what its plugins have (their providers, their voice
// models, which of them need info filtering), and asks the assistant only what its plugins need: whether info filtering can be
// called, which launchers have a gateway, and requests to a launcher's gateway sent with its key (models.usable,
// models.launchers, models.launcher_http).

// hubModels is what hub.json's machines say about models (their launchers), for the hello; the models themselves
// (ai, inbox's, kb's) are the manager's manager.json's.
func (h *Hub) hubModels() assistantwire.HubModels {
	var out assistantwire.HubModels
	for _, m := range h.machinesNow() {
		if len(m.cfg.Launchers) > 0 {
			if out.Launchers == nil {
				out.Launchers = map[string][]assistantwire.ConfiguredLauncher{}
			}
			out.Launchers[m.cfg.ID] = m.cfg.Launchers
		}
		if m.cfg.LauncherRecovery != nil {
			if out.LauncherRecovery == nil {
				out.LauncherRecovery = map[string]assistantwire.LauncherRecovery{}
			}
			out.LauncherRecovery[m.cfg.ID] = *m.cfg.LauncherRecovery
		}
	}
	return out
}

type settingsCopyAdmissionKey struct {
	proof  string
	target assistantwire.ManagerID
}

// One live owner request admits one callback for each selected target and its reviewed revision.
type settingsCopyAdmission struct {
	ctx      context.Context
	source   string
	keys     []assistantwire.SettingsCopyKey
	revision assistantwire.SettingsCopyRevision
	apply    bool
}

func (h *Hub) forwardSettingsCopy(w http.ResponseWriter, r *http.Request) {
	if !userDeviceWrite(principalOf(r.Context())) && (!legacyAppOwner(r.Context()) || forwardedLocal(r)) {
		writeErr(w, http.StatusForbidden, i18n.Err("http-status.forbidden"))
		return
	}
	source, ok := h.owner(w, r, h.byRequest)
	if !ok {
		return
	}
	if h.busWithCapability(source, assistantwire.CapabilitySettingsCopy) == nil && h.busConnOf(source) != nil {
		writeErrCode(w, http.StatusNotFound, assistantwire.CodeSettingsCopyDisabled, i18n.Err("http-status.not_found"))
		return
	}
	r.Header.Del(assistantwire.SettingsCopyProofHeader)
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, assistantwire.SettingsCopyBodyMax))
	if err != nil {
		writeBodyErr(w, err, err)
		return
	}
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	var req assistantwire.SettingsCopyRequest
	execute := r.Pattern == assistantwire.RouteSettingsCopy
	if jsonv2.Unmarshal(body, &req, jsonv2.RejectUnknownMembers(true)) == nil && len(req.Targets) <= assistantwire.SettingsCopyMaxTargets &&
		(!execute || len(req.Keys) > 0 && req.SourceRevision != "") {
		proof := rand.Text()
		r.Header.Set(assistantwire.SettingsCopyProofHeader, proof)
		for _, target := range req.Targets {
			if !execute && target.Revision != "" || string(target.Manager) == source {
				continue
			}
			key := settingsCopyAdmissionKey{proof, target.Manager}
			h.bus.settingsCopyAdmissions.Store(key, &settingsCopyAdmission{
				ctx: r.Context(), source: source, keys: req.Keys, revision: target.Revision, apply: execute,
			})
			defer h.bus.settingsCopyAdmissions.Delete(key)
		}
	}
	if execute {
		h.forwardSend(w, r, source)
		return
	}
	h.forwardHTTP(w, r, source)
}

func (h *Hub) forwardSettingsCopyTarget(ctx context.Context, from string, p assistantwire.SettingsCopyRelay) assistantwire.SettingsCopyOutcome {
	key := settingsCopyAdmissionKey{p.Proof, p.Target}
	value, ok := h.bus.settingsCopyAdmissions.Load(key)
	if !ok {
		return assistantwire.SettingsCopyOutcome{Status: assistantwire.SettingsCopyDenied}
	}
	a := value.(*settingsCopyAdmission)
	if a.ctx.Err() != nil || a.source != from || a.apply != p.Edit.Apply || a.revision != p.Edit.Revision ||
		(len(a.keys) != 0 && !slices.EqualFunc(a.keys, p.Edit.Values, func(key assistantwire.SettingsCopyKey, v assistantwire.SettingsCopyValue) bool { return key == v.Key })) ||
		!h.bus.settingsCopyAdmissions.CompareAndDelete(key, a) {
		return assistantwire.SettingsCopyOutcome{Status: assistantwire.SettingsCopyDenied}
	}
	id := string(p.Target)
	unknown := assistantwire.SettingsCopyOutcome{Status: assistantwire.SettingsCopyUnknown}
	offline := assistantwire.SettingsCopyOutcome{Status: assistantwire.SettingsCopyOffline}
	c := h.busWithCapability(id, assistantwire.CapabilitySettingsCopy)
	if c == nil {
		if h.busConnOf(id) == nil && h.knownManager(ctx, id) {
			return offline
		}
		return unknown
	}
	out, err := buswire.Call(ctx, c, assistantwire.SettingsCopyTargetMethod, p.Edit)
	if err == nil {
		return out
	}
	if errors.Is(err, errBusOffline) && !errors.Is(err, errBusDropped) {
		return offline
	}
	return unknown
}

// agentSettingsRoutes read and write each agent's own settings on a machine, through its node.
func (h *Hub) agentSettingsRoutes(api *http.ServeMux) {
	api.HandleFunc("GET /api/v1/machines/{mid}/claude-settings", h.proxy("claude.settings", func(r *http.Request) any {
		return map[string]any{"locale": h.requestLang(r)}
	}))
	api.HandleFunc("PUT /api/v1/machines/{mid}/claude-settings", h.proxyBodyFor("claude.settings.set", 90*time.Second, func(r *http.Request, p map[string]any) {
		p["locale"] = h.requestLang(r)
	}))
	api.HandleFunc("GET /api/v1/machines/{mid}/codex-settings", h.proxy("codex.settings", nil))
	api.HandleFunc("PUT /api/v1/machines/{mid}/codex-settings", h.proxyBody("codex.settings.set"))
	api.HandleFunc("GET /api/v1/machines/{mid}/agy-settings", h.proxy("agy.settings", nil))
	api.HandleFunc("PUT /api/v1/machines/{mid}/agy-settings", h.proxyBody("agy.settings.set"))
	api.HandleFunc("GET /api/v1/machines/{mid}/omp-settings", h.proxy("omp.settings", nil))
	api.HandleFunc("PUT /api/v1/machines/{mid}/omp-settings", h.proxyBody("omp.settings.set"))
	api.HandleFunc("GET /api/v1/machines/{mid}/grok-settings", h.proxy("grok.settings", nil))
	api.HandleFunc("PUT /api/v1/machines/{mid}/grok-settings", h.proxyBody("grok.settings.set"))
}
