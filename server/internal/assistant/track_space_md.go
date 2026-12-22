package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/spacereview"
	"github.com/nwverse/persona/server/internal/assistant/spacestore"
	"github.com/nwverse/persona/server/internal/assistantwire"

	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/nodeproto"
	"github.com/nwverse/persona/server/internal/proto"
)

const spaceStateTool = "space_state_update"

func (s *Service) trackSpaceMDRoutes() {
	s.handle("GET /api/v1/assistant/tracks/{slug}/space-md", s.documentHTTP)
	s.handle("PUT /api/v1/assistant/tracks/{slug}/space-md", s.documentHTTP)
	s.handle("POST /api/v1/assistant/tracks/{slug}/space-md/adopt", s.documentHTTP)
}

func (s *Service) documentHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && !userOnly(w, r) || r.Method == http.MethodPut && !spacesWriter(w, r) {
		return
	}
	if r.Method == http.MethodPut && r.Header.Get(RoleHeader) == roleExtension {
		opener := r.Header.Get(ExtensionHeader)
		if !s.verifySpaceExtension(r.Context(), r.PathValue("slug"), opener) {
			apierr.WriteCode(w, http.StatusForbidden, "permission_denied", i18n.Err("apierr-apierr.space_extension_forbidden"))
			return
		}
	}
	if docs := s.spaceDocs(); docs != nil {
		docs.ServeHTTP(w, r)
		return
	}
	apierr.Write(w, http.StatusInternalServerError, i18n.Err("assistant-health.space_md_unavailable"))
}

type documentFleet struct{ s *Service }

func (s *Service) spaceDocs() *spacestore.Store { return s.initSpaceDocs(s.runCtx()) }

func (s *Service) initSpaceDocs(ctx context.Context) *spacestore.Store {
	d, ok := s.store().(spacestore.Repository)
	if !ok {
		return nil
	}
	r := &s.trackReg
	r.documentOnce.Do(func() {
		r.docs = spacestore.New(ctx, d, documentFleet{s}, s.logf)
	})
	return r.docs
}

func (h documentFleet) Directory(ctx context.Context, slug string) string {
	if e, ok := h.s.spaceTrack(ctx, slug); ok {
		return trackRel(e)
	}
	return ""
}

func (h documentFleet) Template(ctx context.Context, slug string) string {
	e, _ := h.s.spaceTrack(ctx, slug)
	return h.s.initialSpaceMD(ctx, e)
}

func (h documentFleet) Machines(ctx context.Context, slug string) (string, []Device, []string, bool, error) {
	s := h.s
	cfg := s.settings(ctx)
	trusted := spaceBackfillMachines(cfg)
	for i, id := range trusted {
		trusted[i] = s.canonical(id)
	}
	rows, ok := s.spaceCatalog(ctx)
	if !ok {
		return "", nil, nil, false, errors.New("space catalog unavailable")
	}
	for _, r := range rows {
		if !r.Deleted && !r.Archived && r.Space == slug && s.spaceMachineAllowed(ctx, cfg, r.MachineID, r.SessionID) {
			trusted = append(trusted, s.canonical(r.MachineID))
		}
	}
	return s.canonical(cfg.MachineID), s.devices(ctx), trusted, s.trackPolicy(ctx, slug).DenyMainRead, nil
}

func (h documentFleet) Original(ctx context.Context, id string) bool {
	return h.s.isAssistantSpaceMachine(h.s.settings(ctx), id)
}

func (h documentFleet) Controlled(ctx context.Context, id string) bool {
	return !h.s.machinePending(ctx, id) && !slices.ContainsFunc(h.s.hello(ctx).Assistant.WorkMachines, func(work string) bool { return h.s.sameMachine(id, work) })
}
func (h documentFleet) Announced(id string) bool {
	nodes, ok := h.s.logicalHistory().PhysicalDevices().(nodeAnnouncer)
	return ok && nodes.NodeAnnounced(id, nodeproto.TrackSpaceMD)
}
func (h documentFleet) Call(ctx context.Context, id string, c assistantwire.SpaceMDCall) (out assistantwire.SpaceMD, err error) {
	err = h.s.call(ctx, id, assistantwire.DeviceAssistantSpaceMD, c, &out)
	return
}
func (h documentFleet) Prepare(ctx context.Context, id, slug string) error {
	_, _, err := h.s.prepareSpaceIf(ctx, id, slug, true)
	return err
}

func (s *Service) checkSpaceDocs(ctx context.Context, machine string) {
	if docs := s.spaceDocs(); docs != nil {
		if machine != "" {
			docs.Remember(ctx, s.canonical(machine))
		} else {
			docs.RefreshSeen(ctx, s.devices(ctx))
		}
		for _, slug := range s.spaceTracks(ctx) {
			docs.Signal(slug, machine != "")
		}
	}
}

// spaceTools offers the space-state action only to the space's own verified conversation.
func (s *Service) spaceTools(ctx context.Context, machine, session string) []proto.Tool {
	if session == "" || !s.spaceMachineAllowed(ctx, s.settings(ctx), machine, session) {
		return nil
	}
	space, ok := s.selfSpace(ctx, session)
	if !ok || space == "" {
		return nil
	}
	review := spacereview.New(secondOpinionHost{s: s}).Tools(ctx, machine, session) // opt-in, isolated spaces only
	if _, ok := s.spaceTrack(ctx, space); !ok || space == SpaceHealth {
		return review
	}
	if s.spaceStateRefusal(ctx, machine, session) != "" {
		return review
	}
	return append(review, toolsNamed([]string{spaceStateTool})...)
}

// toolSpaceStateUpdate replaces the managed state block after the same check as discovery.
func (s *Service) toolSpaceStateUpdate(ctx context.Context, machine, self string, args json.RawMessage) (string, error) {
	_, guest, err := s.guestOf(ctx, machine, self)
	if err != nil || guest {
		return "", errors.New(spaceStateTool + " is only for the conversations inside a space")
	}
	if why := s.spaceStateRefusal(ctx, machine, self); why != "" {
		return "", errors.New(why)
	}
	if !slices.ContainsFunc(s.spaceTools(ctx, machine, self), func(t proto.Tool) bool { return t.Name == spaceStateTool }) {
		return "", errors.New(spaceStateTool + " is only for the conversations inside a space")
	}
	var p struct {
		Text string `json:"text"`
	}
	if err := strictParams(spaceStateTool, args, &p); err != nil {
		return "", err
	}
	text := strings.TrimRight(p.Text, "\r\n")
	switch {
	case !utf8.ValidString(text):
		return "", errors.New("text: not UTF-8 text")
	case len(text) > assistantwire.SpaceMDStateMax:
		return "", fmt.Errorf("text is %d bytes; the state block holds at most %d: keep only the current state", len(text), assistantwire.SpaceMDStateMax)
	}
	space, _ := s.selfSpace(ctx, self)
	docs := s.spaceDocs()
	if docs == nil {
		return "", i18n.Err("assistant-health.space_md_unavailable")
	}
	if err := docs.PutState(ctx, space, text); err != nil {
		return "", err
	}
	return "The space state was saved. The rest of SPACE.md is unchanged.", nil
}

// spaceStateRefusal refuses SPACE.md state writes by conversations that talk with other people or were opened by an
// extension for its own ends. The space's own bound extension may write; an unknown or unverified opener may not.
func (s *Service) spaceStateRefusal(ctx context.Context, machine, self string) string {
	if !isOutwardReader(ctx) {
		return ""
	}
	refused := spaceStateTool + " is only for the space's own conversations: this one talks with other people or was opened by an extension for its own use"
	b := &s.origins
	b.mu.Lock()
	if !s.originsLocked(ctx) {
		b.mu.Unlock()
		return refused
	}
	o := b.m[self]
	b.mu.Unlock()
	if o == nil || o.Origin != OriginExtension || o.Ext == "" || !s.sameMachine(machine, o.MachineID) {
		return refused
	}
	space, _ := s.selfSpace(ctx, self)
	if s.ext == nil { // the pure-core/test composition has no live installation registry
		e, ok := s.spaceTrack(ctx, space)
		k, found := s.trackKinds(ctx).Find(e.Kind)
		if !ok || !found || !k.OwnedBy(o.Ext) {
			return refused
		}
		return ""
	}
	if !s.verifySpaceExtension(ctx, space, o.Ext) {
		return refused
	}
	return ""
}
