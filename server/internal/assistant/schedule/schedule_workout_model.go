package schedule

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// workoutSessionMatchesBinding reports whether an existing Health conversation already carries a saved model pick
// matching the workout report's explicitly configured model binding. When it does not (for example, an ongoing Health
// chat started on the main conversation's model before health.workout was configured), continuing in that chat would
// silently route the analysis through the main conversation's model instead of health.workout (#38845).
func (c *Component) workoutSessionMatchesBinding(ctx context.Context, machine, sid string, b assistantwire.ModelBinding) bool {
	pick, ok := c.host.Models().ModelPickOf(ctx, machine, sid)
	if !ok {
		return false
	}
	wantLauncher := strings.TrimPrefix(b.Provider, "launcher.")
	if wantLauncher != "" && pick.Launcher != wantLauncher {
		return false
	}
	launcher := cmp.Or(wantLauncher, pick.Launcher)
	var managed models.StoredLauncher
	var hasManaged bool
	var catalog proto.LauncherModels
	var hasCatalog bool
	if launcher != "" && !proto.IsExternalLauncher(launcher) {
		managed, hasManaged = c.host.Models().ManagedNamed(ctx, launcher)
		cctx, cancel := context.WithTimeout(models.WithLauncherPurpose(ctx, "assistant"), 10*time.Second)
		res, err := c.host.Models().AskLauncherModels(cctx, machine, launcher, false)
		cancel()
		if err == nil && (res.Locked != "" || res.Agent != "" || len(res.Models) > 0) {
			catalog, hasCatalog = res, true
		}
	}
	wantModel, wantEffort := resolveWorkoutComparableModel(managed, hasManaged, catalog, hasCatalog, b.Model, b.Effort)
	pickModel, pickEffort := resolveWorkoutComparableModel(managed, hasManaged, catalog, hasCatalog, pick.Model, pick.Effort)
	if launcher != "" && proto.IsExternalLauncher(launcher) {
		if e, err := c.host.Models().ExternalTarget(ctx, machine, launcher); err == nil {
			if m, err := models.ExternalModel(e, wantModel); err == nil && m != "" {
				wantModel = m
			}
			if m, err := models.ExternalModel(e, pickModel); err == nil && m != "" {
				pickModel = m
			}
		}
	}
	if !workoutModelsEqual(wantModel, pickModel) {
		return false
	}
	if wantEffort != "" && pickEffort != wantEffort {
		return false
	}
	return true
}

func resolveWorkoutComparableModel(managed models.StoredLauncher, hasManaged bool, catalog proto.LauncherModels, hasCatalog bool, model, effort string) (string, string) {
	model = strings.TrimSpace(model)
	if model == "default" {
		model = ""
	}
	effort = strings.ToLower(strings.TrimSpace(effort))
	if effort == "auto" {
		effort = ""
	}
	if hasCatalog && strings.TrimSpace(catalog.Locked) != "" {
		return strings.TrimSpace(catalog.Locked), effort
	}
	if hasManaged {
		if model == "" && strings.TrimSpace(managed.Model) != "" {
			model = strings.TrimSpace(managed.Model)
		}
		if model != "" {
			model = managedTierModel(managed, model)
		}
	}
	if hasCatalog {
		if model == "" {
			for _, row := range catalog.Models {
				if row.Default && !row.Custom {
					model = cmp.Or(strings.TrimSpace(row.Resolved), strings.TrimSpace(row.ID))
					if model == "default" {
						model = ""
					}
					break
				}
			}
		}
		if model != "" {
			opts := proto.CatalogResolveOptions{AllowDefaultEffort: true, AllowAliasMatch: catalog.Agent != "agy"}
			if match := proto.ResolveCatalogModelEffort(catalog.Models, model, effort, opts); match.Matched {
				if match.Folded {
					model, effort = match.ConcreteModel, ""
				} else {
					model = canonicalCatalogModelID(catalog.Models, match.ConcreteModel)
				}
			}
		}
	}
	return model, effort
}

func managedTierModel(managed models.StoredLauncher, model string) string {
	core := proto.TrimModelWindow(model)
	window := model[len(core):]
	var target string
	switch strings.ToLower(core) {
	case "opus":
		target = strings.TrimSpace(managed.OpusModel)
	case "sonnet":
		target = strings.TrimSpace(managed.SonnetModel)
	case "haiku":
		target = strings.TrimSpace(managed.HaikuModel)
	case "fable":
		target = strings.TrimSpace(managed.FableModel)
	default:
		return model
	}
	if target == "" {
		target = strings.TrimSpace(managed.Model)
	}
	if target == "" {
		return model
	}
	if window != "" && proto.TrimModelWindow(target) == target {
		return target + window
	}
	return target
}

func canonicalCatalogModelID(catalog []proto.AgentModel, concrete string) string {
	core := proto.TrimModelWindow(concrete)
	window := concrete[len(core):]
	for _, row := range catalog {
		if row.Custom || strings.TrimSpace(row.ID) == "" {
			continue
		}
		if strings.EqualFold(proto.TrimModelWindow(row.ID), core) {
			if resolved := strings.TrimSpace(row.Resolved); resolved != "" {
				if window != "" && proto.TrimModelWindow(resolved) == resolved {
					return resolved + window
				}
				return resolved
			}
			return concrete
		}
	}
	return concrete
}

func workoutModelsEqual(want, pick string) bool {
	if want == "" && pick == "" {
		return true
	}
	if want == "" || pick == "" {
		return false
	}
	want1M := proto.TrimModelWindow(want) != want
	pick1M := proto.TrimModelWindow(pick) != pick
	if want1M != pick1M {
		return false
	}
	return strings.EqualFold(want, pick) || proto.SameLauncherModel(pick, want)
}
