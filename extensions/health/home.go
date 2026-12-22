package main

import (
	"context"
	"errors"
	"strings"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

type areaPresentation struct {
	titleKey  string
	detailKey string
	icon      string
	color     string
}

func presentation(area healthapi.AreaID) areaPresentation {
	switch area {
	case healthapi.AreaIntake:
		return areaPresentation{"area.intake.title", "area.intake.detail", "droplet", "blue"}
	case healthapi.AreaStrength:
		return areaPresentation{"area.strength.title", "area.strength.detail", "bolt", "orange"}
	case healthapi.AreaActivity:
		return areaPresentation{"area.activity.title", "area.activity.detail", "trend_up", "pink"}
	case healthapi.AreaArchive:
		return areaPresentation{"area.archive.title", "area.archive.detail", "folder", "gray"}
	case healthapi.AreaDevices:
		return areaPresentation{"area.devices.title", "area.devices.detail", "wifi", "green"}
	default:
		return areaPresentation{"home.title", "unavailable.detail", "heart", "pink"}
	}
}

func (svc *service) render(ctx context.Context, req *ext.UIRequest) (*wire.View, error) {
	lang := svc.language(req)
	req = withLanguage(req, lang)
	route, err := healthapi.ParseRoute(req.State)
	if err != nil {
		return svc.unavailableView(lang, true), nil
	}
	if route.Area == healthapi.AreaHome {
		return svc.homeView(ctx, lang), nil
	}
	feature, ok := svc.registry.Feature(route.Area)
	if !ok || feature.Page == nil {
		return svc.unavailableView(lang, false), nil
	}
	view, err := feature.Page.Render(ctx, healthapi.PageRequest{UIRequest: req, Access: svc.access})
	if err != nil {
		return nil, err
	}
	if view.Title == "" {
		view.Title = text(lang, presentation(route.Area).titleKey)
	}
	return finalizeView(view, req.State)
}

func (svc *service) action(ctx context.Context, req *ext.UIRequest) (*wire.ActionResult, error) {
	lang := svc.language(req)
	req = withLanguage(req, lang)
	if req.Action == "" {
		view, err := svc.render(ctx, req)
		if err != nil {
			return nil, err
		}
		return &wire.ActionResult{View: view}, nil
	}
	if req.Action == "home" || req.Action == "back" {
		return &wire.ActionResult{View: svc.homeView(ctx, lang)}, nil
	}
	if area, ok := openAction(req.Action); ok {
		feature, registered := svc.registry.Feature(area)
		if !registered || feature.Page == nil {
			return &wire.ActionResult{
				View:  svc.homeView(ctx, lang),
				Toast: text(lang, "toast.unavailable"),
			}, nil
		}
		target := *req
		target.State = healthapi.StateForArea(area)
		target.Action = ""
		view, err := feature.Page.Render(ctx, healthapi.PageRequest{UIRequest: &target, Access: svc.access})
		if err != nil {
			return nil, err
		}
		if view.Title == "" {
			view.Title = text(lang, presentation(area).titleKey)
		}
		view, err = finalizeView(view, target.State)
		if err != nil {
			return nil, err
		}
		return &wire.ActionResult{View: view}, nil
	}

	route, err := healthapi.ParseRoute(req.State)
	if err != nil {
		return &wire.ActionResult{View: svc.unavailableView(lang, true)}, nil
	}
	if route.Area == healthapi.AreaHome {
		return &wire.ActionResult{
			View:  svc.homeView(ctx, lang),
			Toast: text(lang, "toast.unknown_action"),
		}, nil
	}
	feature, ok := svc.registry.Feature(route.Area)
	if !ok || feature.Page == nil {
		return &wire.ActionResult{
			View:  svc.unavailableView(lang, false),
			Toast: text(lang, "toast.unavailable"),
		}, nil
	}
	if writer, ok := feature.Page.(healthapi.WritePage); ok {
		if capability, write := writer.WriteCapability(req.Action); write && !svc.access.Allows(capability) {
			return nil, &ext.Error{
				Code:    wire.ErrorCodePermissionDenied,
				Message: text(lang, "toast.unavailable"),
			}
		}
	}
	result, err := feature.Page.Action(ctx, healthapi.PageRequest{UIRequest: req, Access: svc.access})
	if err != nil {
		return nil, err
	}
	if result == nil {
		view, err := svc.render(ctx, req)
		if err != nil {
			return nil, err
		}
		return &wire.ActionResult{View: view}, nil
	}
	if result.View != nil {
		result.View, err = finalizeView(result.View, req.State)
		if err != nil {
			return nil, err
		}
	}
	if result.Push != nil && len(result.Push.State) > healthapi.MaxStateBytes {
		return nil, healthapi.ErrInvalidState
	}
	return result, nil
}

func openAction(action string) (healthapi.AreaID, bool) {
	const prefix = "open:"
	if !strings.HasPrefix(action, prefix) {
		return "", false
	}
	area := healthapi.AreaID(strings.TrimPrefix(action, prefix))
	return area, area.Known()
}

func (svc *service) homeView(ctx context.Context, lang string) *wire.View {
	now := svc.clock.Now()
	rows := make([]wire.Component, 0, len(healthapi.Areas()))
	for _, area := range healthapi.Areas() {
		look := presentation(area)
		row := wire.Component{
			Type:      "row",
			Key:       string(area),
			Title:     text(lang, look.titleKey),
			Subtitle:  text(lang, look.detailKey),
			Icon:      look.icon,
			IconColor: look.color,
		}
		feature, registered := svc.registry.Feature(area)
		switch {
		case !registered:
			row.Value = text(lang, "status.not_connected")
		case feature.Status == nil:
			row.Value = text(lang, "status.unavailable")
		default:
			status, err := feature.Status.HealthStatus(ctx, healthapi.StatusRequest{Locale: lang, Now: now, Access: svc.access})
			switch {
			case err != nil:
				row.Value = text(lang, "status.unavailable")
			default:
				if status.Detail != "" {
					row.Subtitle = status.Detail
				}
				if status.Value != "" {
					row.Value = status.Value
				} else if !status.Ready {
					row.Value = text(lang, "status.unavailable")
				}
			}
		}
		if registered && feature.Page != nil {
			state := healthapi.StateForArea(area)
			row.Action = &wire.Action{
				ID:   "open:" + string(area),
				Push: &wire.Push{State: state, Title: row.Title},
			}
		}
		rows = append(rows, row)
	}
	return &wire.View{
		Title:   text(lang, "home.title"),
		State:   "",
		NoCache: true,
		Sections: []wire.Section{
			{
				Key:   "today",
				Title: text(lang, "home.today"),
				Items: []wire.Component{{Type: "text", Text: text(lang, "home.intro"), Style: "secondary"}},
			},
			{Key: "areas", Title: text(lang, "home.areas"), Items: rows},
			{
				Key:   "privacy",
				Title: text(lang, "home.privacy"),
				Items: []wire.Component{{Type: "text", Text: text(lang, "home.privacy_body"), Style: "caption"}},
			},
		},
	}
}

func (svc *service) unavailableView(lang string, invalidState bool) *wire.View {
	detailKey := "unavailable.detail"
	if invalidState {
		detailKey = "unavailable.invalid"
	}
	return &wire.View{
		Title:   text(lang, "unavailable.title"),
		State:   "",
		NoCache: true,
		Sections: []wire.Section{{
			Key: "unavailable",
			Items: []wire.Component{
				{Type: "text", Text: text(lang, detailKey), Style: "secondary"},
				{Type: "button", Title: text(lang, "unavailable.home"), Action: &wire.Action{ID: "home"}},
			},
		}},
	}
}

func withLanguage(req *ext.UIRequest, lang string) *ext.UIRequest {
	if req == nil {
		return &ext.UIRequest{UIParams: wire.UIParams{Locale: lang}}
	}
	clone := *req
	clone.Locale = lang
	return &clone
}

func finalizeView(view *wire.View, preserveState string) (*wire.View, error) {
	if view == nil {
		return nil, errors.New("health: feature returned a nil view")
	}
	if view.State == "" && preserveState != "" {
		view.State = preserveState
	}
	if len(view.State) > healthapi.MaxStateBytes {
		return nil, healthapi.ErrInvalidState
	}
	// Every Health page can contain sensitive records. Never let a client cache it.
	view.NoCache = true
	return view, nil
}
