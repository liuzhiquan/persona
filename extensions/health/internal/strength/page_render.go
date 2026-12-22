package strength

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

const pageSetLimit = 50

// Render draws one strength page. Every return path passes wire.CheckView and
// read-only renders have all write controls removed a second time as a final
// fail-closed pass.
func (s *Strength) Render(ctx context.Context, req healthapi.PageRequest) (*wire.View, error) {
	ui := req.UIRequest
	if ui == nil {
		ui = &ext.UIRequest{}
		req.UIRequest = ui
	}
	state, err := parsePageState(ui.State)
	if err != nil {
		return nil, err
	}
	if state.Op == "" {
		state.Op = string(newCommandID())
	}
	lang := s.language(req.Locale)
	return s.renderView(ctx, state, lang, req.Can(healthapi.CapabilityStrengthWrite))
}

func (s *Strength) renderView(ctx context.Context, state pageState, lang string, canWrite bool) (*wire.View, error) {
	title, sections, err := s.buildSections(ctx, &state, lang, canWrite)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrDraftNotFound) {
			title, sections = s.messagePage(lang, "not_found")
		} else {
			title, sections = s.messagePage(lang, "unavailable")
		}
	}
	encoded, err := encodePageState(state)
	if err != nil {
		return nil, err
	}
	view := &wire.View{Title: title, State: encoded, NoCache: true, Sections: sections}
	if !canWrite {
		stripWriteControls(view)
	}
	return checkedView(view)
}

func (s *Strength) buildSections(ctx context.Context, state *pageState, lang string, canWrite bool) (string, []wire.Section, error) {
	if s.store == nil {
		title, sections := s.messagePage(lang, "unavailable")
		return title, sections, nil
	}
	switch state.Page {
	case "strength":
		return s.overviewSections(ctx, *state, lang, canWrite)
	case "strength.exercises":
		return s.exercisesSections(ctx, *state, lang, canWrite)
	case "strength.exercise":
		return s.exerciseSections(ctx, *state, lang, canWrite)
	case "strength.workouts":
		return s.workoutsSections(ctx, lang)
	case "strength.workout":
		return s.workoutSections(ctx, *state, lang)
	case "strength.plans":
		return s.plansSections(ctx, lang)
	case "strength.report":
		return s.reportSections(ctx, *state, lang)
	case "strength.draft":
		return s.draftSections(ctx, state, lang, canWrite)
	default:
		title, sections := s.messagePage(lang, "not_found")
		return title, sections, nil
	}
}

func (s *Strength) overviewSections(ctx context.Context, state pageState, lang string, canWrite bool) (string, []wire.Section, error) {
	now := s.clock.Now()
	summary, err := s.store.Summary(ctx, now.AddDate(0, 0, -7))
	if err != nil {
		return "", nil, err
	}
	drafts, err := s.store.OpenDrafts(ctx)
	if err != nil {
		return "", nil, err
	}
	summaryItems := []wire.Component{
		{Type: "row", Key: "overview-sets", Title: tr(lang, "overview.sets"), Value: strconv.Itoa(summary.Sets)},
		{Type: "row", Key: "overview-workouts", Title: tr(lang, "overview.workouts"), Value: strconv.Itoa(summary.Workouts)},
	}
	sections := []wire.Section{{Key: "overview", Title: tr(lang, "overview.week"), Items: summaryItems}}

	draftItems := make([]wire.Component, 0, len(drafts)+1)
	if len(drafts) == 0 {
		draftItems = append(draftItems, wire.Component{Type: "text", Text: tr(lang, "overview.no_drafts"), Style: "secondary"})
	}
	for _, draft := range drafts {
		if len(draftItems) >= pageSetLimit {
			break
		}
		title := tr(lang, "draft.kind_workout")
		if draft.Kind == DraftPlan {
			title = tr(lang, "draft.kind_plan")
		}
		draftItems = append(draftItems, wire.Component{
			Type: "row", Key: "overview-draft-" + string(draft.ID), Title: title,
			Subtitle: tr(lang, "draft.updated", "at", formatTime(draft.UpdatedAt, s.location)),
			Action:   openAction("draft.open", "id", string(draft.ID)),
		})
	}
	sections = append(sections, wire.Section{Key: "drafts", Title: tr(lang, "overview.drafts"), Items: draftItems})

	navigation := []wire.Component{
		navButton(tr(lang, "action.exercises"), "exercises"),
		navButton(tr(lang, "action.workouts"), "workouts"),
		navButton(tr(lang, "action.plans"), "plans"),
		navButton(tr(lang, "action.report"), "report"),
	}
	if canWrite {
		navigation = append(navigation, wire.Component{
			Type: "button", Title: tr(lang, "action.new_workout"),
			Action: &wire.Action{ID: "draft.new", Values: map[string]string{"kind": string(DraftWorkout)}},
		})
	}
	sections = append(sections, wire.Section{Key: "navigation", Items: navigation})
	return tr(lang, "area.title"), sections, nil
}

func (s *Strength) exercisesSections(ctx context.Context, state pageState, lang string, canWrite bool) (string, []wire.Section, error) {
	exercises, err := s.store.ListExercises(ctx, false)
	if err != nil {
		return "", nil, err
	}
	items := make([]wire.Component, 0, min(len(exercises), pageSetLimit)+2)
	if len(exercises) == 0 {
		items = append(items, wire.Component{Type: "text", Text: tr(lang, "exercises.empty"), Style: "secondary"})
	}
	for _, exercise := range exercises {
		if len(items) >= pageSetLimit {
			break
		}
		row := wire.Component{
			Type: "row", Key: "exercise-" + string(exercise.ID), Title: exercise.Name,
			Subtitle: exerciseSubtitle(exercise, lang),
			Value:    tr(lang, "exercise.custom"),
			Action:   openAction("exercise.open", "id", string(exercise.ID)),
		}
		if exercise.CatalogKey != "" {
			row.Value = tr(lang, "exercise.linked")
		}
		if canWrite {
			row.Actions = []wire.RowAction{{
				Title: tr(lang, "action.delete"), Role: wire.ButtonRoleDestructive,
				Action: wire.Action{
					ID: "exercise.delete", Confirm: tr(lang, "confirm.delete_exercise", "name", exercise.Name),
					Values: map[string]string{"id": string(exercise.ID)},
				},
			}}
		}
		items = append(items, row)
	}
	sections := []wire.Section{{Key: "exercises", Title: tr(lang, "exercises.title"), Items: items}}
	if canWrite {
		sections = append(sections, wire.Section{Key: "new-exercise", Title: tr(lang, "exercises.create"), Items: []wire.Component{
			{Type: "field", Name: "new_exercise", Label: tr(lang, "field.exercise_name"), Kind: "text", Placeholder: tr(lang, "field.exercise_placeholder")},
			{Type: "button", Title: tr(lang, "action.create"), Action: &wire.Action{ID: "exercise.create", Submit: true}},
		}})
	}
	sections = append(sections, backSection(lang))
	return tr(lang, "exercises.title"), sections, nil
}

func (s *Strength) exerciseSections(ctx context.Context, state pageState, lang string, canWrite bool) (string, []wire.Section, error) {
	exercise, err := s.store.Exercise(ctx, ExerciseID(state.Exercise))
	if err != nil {
		return "", nil, err
	}
	if exercise == nil || exercise.DeletedAt != nil {
		return "", nil, ErrNotFound
	}
	details := []wire.Component{
		{Type: "row", Key: "exercise-detail", Title: exercise.Name, Subtitle: exerciseSubtitle(*exercise, lang)},
	}
	if equipment := equipmentName(lang, exercise.Equipment); equipment != "" {
		details = append(details, wire.Component{Type: "row", Key: "exercise-equipment", Title: tr(lang, "exercise.equipment"), Value: equipment})
	}
	sections := []wire.Section{{Key: "exercise", Title: tr(lang, "exercise.details"), Items: details}}

	entry, catalogOK := s.CatalogEntry(ctx, exercise.CatalogKey)
	catalogItems := []wire.Component{}
	switch {
	case exercise.CatalogKey == "":
		catalogItems = append(catalogItems, wire.Component{Type: "text", Text: tr(lang, "exercise.unlinked"), Style: "secondary"})
	case !catalogOK:
		catalogItems = append(catalogItems,
			wire.Component{Type: "text", Text: tr(lang, "exercise.catalog_offline"), Style: "secondary"},
			wire.Component{Type: "text", Text: tr(lang, "exercise.link_preserved"), Style: "caption"},
		)
	default:
		catalogItems = append(catalogItems, wire.Component{
			Type: "row", Key: "exercise-catalog", Title: tr(lang, "exercise.catalog"),
			Value: entry.Name.For(lang),
		})
	}
	if catalogOK {
		for i, instruction := range entry.Instructions {
			if i >= 12 {
				break
			}
			text := instruction.For(lang)
			if text != "" {
				catalogItems = append(catalogItems, wire.Component{Type: "text", Key: "catalog-step-" + strconv.Itoa(i), Text: text})
			}
		}
	}
	sections = append(sections, wire.Section{Key: "catalog", Title: tr(lang, "exercise.catalog"), Items: catalogItems})

	if catalogOK && s.media != nil {
		pack := s.media.Resolve(ctx, entry)
		if len(pack.Images) > 0 {
			mediaItems := make([]wire.Component, 0, len(pack.Images))
			for i, asset := range pack.Images {
				mediaItems = append(mediaItems, wire.Component{
					Type: wire.ComponentImage, Key: "exercise-media-" + strconv.Itoa(i),
					Src: &wire.ImageSource{Ref: asset.Ref, Width: asset.Width, Height: asset.Height},
					Alt: exercise.Name, Aspect: wire.ImageAspectAuto, Fit: wire.ImageFitFit,
				})
			}
			license := pack.License
			if license.Attribution == "" && license.SPDX == "" {
				license = entry.License
			}
			if license.Attribution != "" {
				mediaItems = append(mediaItems, wire.Component{
					Type: "text", Key: "media-attribution", Style: "caption",
					Text: tr(lang, "media.attribution", "attribution", license.Attribution),
				})
			}
			if safeHTTPSURL(license.NoticeURL) {
				mediaItems = append(mediaItems, wire.Component{
					Type: "link", Key: "media-license", Title: tr(lang, "media.license"), URL: license.NoticeURL,
				})
			}
			sections = append(sections, wire.Section{Key: "media", Title: tr(lang, "media.title"), Items: mediaItems})
		}
	}

	recent, err := s.store.ListSets(ctx, SetFilter{ExerciseID: exercise.ID, ActiveOnly: true, Limit: 10})
	if err != nil {
		return "", nil, err
	}
	if len(recent) > 0 {
		items := make([]wire.Component, 0, len(recent))
		for i, set := range recent {
			if set.DeletedAt != nil {
				continue
			}
			value := formatSet(set)
			if set.Warmup {
				value += " · " + tr(lang, "set.warmup")
			}
			items = append(items, wire.Component{
				Type: "row", Key: "exercise-set-" + strconv.Itoa(i),
				Title: formatTime(set.At, s.location), Value: value,
			})
		}
		if len(items) > 0 {
			sections = append(sections, wire.Section{Key: "recent", Title: tr(lang, "exercise.recent"), Items: items})
		}
	}

	if canWrite {
		editItems := []wire.Component{
			{Type: "field", Name: "name", Label: tr(lang, "field.exercise_name"), Kind: "text", Value: exercise.Name},
			{Type: "button", Title: tr(lang, "action.rename"), Action: &wire.Action{
				ID: "exercise.update", Submit: true, Values: map[string]string{"id": string(exercise.ID)},
			}},
		}
		sections = append(sections, wire.Section{Key: "edit", Title: tr(lang, "exercise.edit"), Items: editItems})

		linkItems := []wire.Component{}
		if s.catalog != nil {
			candidates, _ := s.catalog.SearchCatalog(ctx, "", 12)
			for _, candidate := range candidates {
				if candidate.Key == exercise.CatalogKey {
					continue
				}
				linkItems = append(linkItems, wire.Component{
					Type: "button", Title: tr(lang, "action.link_catalog", "name", candidate.Name.For(lang)),
					Action: &wire.Action{ID: "catalog.link", Values: map[string]string{
						"id": string(exercise.ID), "key": string(candidate.Key), "expected": string(exercise.CatalogKey),
					}},
				})
			}
		}
		if exercise.CatalogKey != "" {
			linkItems = append(linkItems, wire.Component{
				Type: "button", Title: tr(lang, "action.unlink_catalog"),
				Action: &wire.Action{ID: "catalog.link", Values: map[string]string{
					"id": string(exercise.ID), "key": "", "expected": string(exercise.CatalogKey),
				}},
			})
		}
		if len(linkItems) > 0 {
			sections = append(sections, wire.Section{Key: "link", Title: tr(lang, "exercise.link"), Items: linkItems})
		}

		sections = append(sections, wire.Section{Key: "danger", Items: []wire.Component{{
			Type: "button", Title: tr(lang, "action.delete"), Role: wire.ButtonRoleDestructive,
			Action: &wire.Action{
				ID: "exercise.delete", Confirm: tr(lang, "confirm.delete_exercise", "name", exercise.Name),
				Values: map[string]string{"id": string(exercise.ID)},
			},
		}}})
	}
	sections = append(sections, backSection(lang))
	return exercise.Name, sections, nil
}

func (s *Strength) workoutsSections(ctx context.Context, lang string) (string, []wire.Section, error) {
	now := s.clock.Now()
	workouts, err := s.store.WorkoutsBetween(ctx, now.AddDate(0, 0, -90), now.Add(24*time.Hour), pageSetLimit)
	if err != nil {
		return "", nil, err
	}
	items := make([]wire.Component, 0, len(workouts)+1)
	if len(workouts) == 0 {
		items = append(items, wire.Component{Type: "text", Text: tr(lang, "workouts.empty"), Style: "secondary"})
	}
	for _, workout := range workouts {
		items = append(items, wire.Component{
			Type: "row", Key: "workout-" + string(workout.ID),
			Title:  formatTime(workout.Start, s.location),
			Value:  tr(lang, "workout.open"),
			Action: openAction("workout.open", "id", string(workout.ID)),
		})
	}
	return tr(lang, "workouts.title"), []wire.Section{
		{Key: "workouts", Title: tr(lang, "workouts.title"), Items: items},
		backSection(lang),
	}, nil
}

func (s *Strength) workoutSections(ctx context.Context, state pageState, lang string) (string, []wire.Section, error) {
	workout, sets, err := s.Workout(ctx, WorkoutID(state.Workout))
	if err != nil {
		return "", nil, err
	}
	if workout == nil {
		return "", nil, ErrNotFound
	}
	exercises, err := s.exerciseMap(ctx)
	if err != nil {
		return "", nil, err
	}
	items := make([]wire.Component, 0, len(sets)+1)
	if len(sets) == 0 {
		items = append(items, wire.Component{Type: "text", Text: tr(lang, "workout.empty"), Style: "secondary"})
	}
	for i, set := range sets {
		if set.DeletedAt != nil {
			continue
		}
		name := exercises[set.ExerciseID].Name
		if name == "" {
			name = tr(lang, "report.unknown_exercise")
		}
		value := formatSet(set)
		if set.Warmup {
			value += " · " + tr(lang, "set.warmup")
		}
		items = append(items, wire.Component{
			Type: "row", Key: "workout-set-" + strconv.Itoa(i), Title: name,
			Subtitle: formatTime(set.At, s.location), Value: value,
		})
	}
	sections := []wire.Section{
		{Key: "workout", Title: formatTime(workout.Start, s.location), Items: items},
		{Key: "workout-actions", Items: []wire.Component{
			navButtonWithValues(tr(lang, "action.report_workout"), "report.workout", map[string]string{"id": string(workout.ID)}),
		}},
		backSection(lang),
	}
	return tr(lang, "workout.title"), sections, nil
}

func (s *Strength) plansSections(ctx context.Context, lang string) (string, []wire.Section, error) {
	plans, err := s.Plans(ctx)
	if err != nil {
		return "", nil, err
	}
	exercises, err := s.exerciseMap(ctx)
	if err != nil {
		return "", nil, err
	}
	items := []wire.Component{}
	if len(plans) == 0 {
		items = append(items, wire.Component{Type: "text", Text: tr(lang, "plans.empty"), Style: "secondary"})
	}
	for _, plan := range plans {
		day := plan.Day
		if day.IsZero() {
			day = plan.UpdatedAt
		}
		items = append(items, wire.Component{
			Type: "row", Key: "plan-" + string(plan.ID), Title: day.In(s.location).Format("2006-01-02"),
			Value: countText(lang, "plan.entry_one", "plan.entry_many", len(plan.Entries)),
		})
		for i, entry := range plan.Entries {
			name := exercises[entry.ExerciseID].Name
			if name == "" {
				name = tr(lang, "report.unknown_exercise")
			}
			items = append(items, wire.Component{
				Type: "row", Key: "plan-" + string(plan.ID) + "-entry-" + strconv.Itoa(i),
				Title: name, Value: tr(lang, "plan.entry_value", "sets", entry.Sets, "reps", entry.Reps),
			})
		}
	}
	return tr(lang, "plans.title"), []wire.Section{
		{Key: "plans", Title: tr(lang, "plans.title"), Items: items},
		backSection(lang),
	}, nil
}

func (s *Strength) reportSections(ctx context.Context, state pageState, lang string) (string, []wire.Section, error) {
	query := ReportQuery{Days: state.Days}
	if state.Page == "strength.report" && validRecordID(state.Workout, 128) {
		query.WorkoutID = WorkoutID(state.Workout)
	}
	report, err := s.Report(ctx, query)
	if err != nil {
		return "", nil, err
	}
	items := []wire.Component{
		{Type: "row", Key: "report-workouts", Title: tr(lang, "report.workouts"), Value: strconv.Itoa(report.Workouts)},
		{Type: "row", Key: "report-sets", Title: tr(lang, "report.sets"), Value: strconv.Itoa(report.Sets)},
		{Type: "row", Key: "report-reps", Title: tr(lang, "report.reps"), Value: strconv.Itoa(report.Reps)},
		{Type: "row", Key: "report-volume", Title: tr(lang, "report.volume"), Value: formatKg(report.VolumeKg)},
	}
	sections := []wire.Section{{Key: "report-summary", Title: tr(lang, "report.summary"), Items: items}}

	exerciseItems := []wire.Component{}
	if len(report.Exercises) == 0 {
		exerciseItems = append(exerciseItems, wire.Component{Type: "text", Text: tr(lang, "report.empty"), Style: "secondary"})
	}
	for _, exercise := range report.Exercises {
		name := exercise.Name
		if name == "" {
			name = tr(lang, "report.unknown_exercise")
		}
		exerciseItems = append(exerciseItems, wire.Component{
			Type: "row", Key: "report-exercise-" + string(exercise.ExerciseID), Title: name,
			Value:  tr(lang, "report.exercise_value", "sets", exercise.Sets, "reps", exercise.Reps, "volume", formatKg(exercise.VolumeKg)),
			Detail: tr(lang, "report.exercise_detail", "weight", formatKg(exercise.BestWeightKg), "e1rm", formatKg(exercise.EstimatedOneRMKg)),
		})
	}
	sections = append(sections, wire.Section{Key: "report-exercises", Title: tr(lang, "report.exercises"), Items: exerciseItems})

	if report.WorkoutID == "" {
		rangeItems := []wire.Component{}
		for _, days := range []int{30, 90, 365} {
			rangeItems = append(rangeItems, navButtonWithValues(
				tr(lang, "report.days", "days", days), "report.range", map[string]string{"days": strconv.Itoa(days)},
			))
		}
		sections = append(sections, wire.Section{Key: "report-range", Items: rangeItems})
	}
	sections = append(sections, backSection(lang))
	return tr(lang, "report.title"), sections, nil
}

func (s *Strength) draftSections(ctx context.Context, state *pageState, lang string, canWrite bool) (string, []wire.Section, error) {
	draft, err := s.store.Draft(ctx, DraftID(state.Draft))
	if err != nil {
		return "", nil, err
	}
	if draft == nil {
		return "", nil, ErrDraftNotFound
	}
	state.Revision = draft.Revision
	exercises, err := s.exerciseMap(ctx)
	if err != nil {
		return "", nil, err
	}
	status := tr(lang, "draft.status_open")
	switch draft.Status {
	case DraftSaved:
		status = tr(lang, "draft.status_saved")
	case DraftDiscarded:
		status = tr(lang, "draft.status_discarded")
	}
	sections := []wire.Section{{Key: "draft-status", Items: []wire.Component{
		{Type: "row", Key: "draft-status-row", Title: status, Value: formatTime(draft.UpdatedAt, s.location)},
	}}}

	workoutItems := make([]wire.Component, 0, len(draft.Body.Sets)+1)
	if draft.Kind == DraftWorkout && len(draft.Body.Sets) == 0 {
		workoutItems = append(workoutItems, wire.Component{Type: "text", Text: tr(lang, "draft.empty"), Style: "secondary"})
	}
	for i, set := range draft.Body.Sets {
		name := exercises[set.ExerciseID].Name
		if name == "" {
			name = tr(lang, "report.unknown_exercise")
		}
		row := wire.Component{
			Type: "row", Key: "draft-set-" + strconv.Itoa(i), Title: name,
			Value: formatDraftSet(set),
		}
		if set.Warmup {
			row.Subtitle = tr(lang, "set.warmup")
		}
		if canWrite && draft.Status == DraftOpen {
			row.Actions = []wire.RowAction{{
				Title: tr(lang, "action.remove"), Role: wire.ButtonRoleDestructive,
				Action: wire.Action{
					ID: "draft.remove_set", Confirm: tr(lang, "confirm.remove_set"),
					Values: map[string]string{"index": strconv.Itoa(i)},
				},
			}}
		}
		workoutItems = append(workoutItems, row)
	}
	if draft.Kind == DraftWorkout {
		sections = append(sections, wire.Section{Key: "draft-sets", Title: tr(lang, "draft.sets"), Items: workoutItems})
	}

	if draft.Kind == DraftPlan {
		planItems := []wire.Component{}
		if len(draft.Body.PlanEntries) == 0 {
			planItems = append(planItems, wire.Component{Type: "text", Text: tr(lang, "draft.plan_empty"), Style: "secondary"})
		}
		for i, entry := range draft.Body.PlanEntries {
			name := exercises[entry.ExerciseID].Name
			if name == "" {
				name = tr(lang, "report.unknown_exercise")
			}
			planItems = append(planItems, wire.Component{
				Type: "row", Key: "draft-plan-entry-" + strconv.Itoa(i), Title: name,
				Value: tr(lang, "plan.entry_value", "sets", entry.Sets, "reps", entry.Reps),
			})
		}
		sections = append(sections, wire.Section{Key: "draft-plan", Title: tr(lang, "draft.plan"), Items: planItems})
	}

	if canWrite && draft.Status == DraftOpen {
		if draft.Kind == DraftWorkout {
			active := make([]Exercise, 0, len(exercises))
			for _, exercise := range exercises {
				if exercise.DeletedAt == nil {
					active = append(active, exercise)
				}
			}
			sort.Slice(active, func(i, j int) bool {
				if active[i].Name != active[j].Name {
					return active[i].Name < active[j].Name
				}
				return active[i].ID < active[j].ID
			})
			if len(active) > 0 {
				choices := make([]wire.Choice, 0, min(len(active), pageSetLimit))
				for _, exercise := range active {
					if len(choices) >= pageSetLimit {
						break
					}
					choices = append(choices, wire.Choice{Value: string(exercise.ID), Title: exercise.Name})
				}
				form := []wire.Component{
					{Type: "field", Name: "exercise", Label: tr(lang, "field.exercise"), Kind: "choice", Choices: choices},
					{Type: "field", Name: "weight", Label: tr(lang, "field.weight"), Kind: "number", Placeholder: "20"},
					{Type: "field", Name: "reps", Label: tr(lang, "field.reps"), Kind: "number", Placeholder: "10"},
					{Type: "row", Key: "draft-warmup", Title: tr(lang, "field.warmup"), Control: &wire.RowControl{
						Kind: wire.RowControlKindSwitch, Name: "warmup", On: state.Warmup,
						Action: wire.Action{ID: "draft.warmup"},
					}},
					{Type: "button", Title: tr(lang, "action.add_set"), Action: &wire.Action{ID: "draft.add_set", Submit: true}},
				}
				sections = append(sections, wire.Section{Key: "draft-add", Title: tr(lang, "draft.add_set"), Items: form})
			}
		}
		actions := []wire.Component{
			{Type: "button", Title: tr(lang, "action.save_draft"), Action: &wire.Action{ID: "draft.save"}},
			{Type: "button", Title: tr(lang, "action.settle"), Action: &wire.Action{
				ID: "draft.settle", Confirm: tr(lang, "confirm.settle"),
			}},
			{Type: "button", Title: tr(lang, "action.discard"), Role: wire.ButtonRoleDestructive, Action: &wire.Action{
				ID: "draft.discard", Confirm: tr(lang, "confirm.discard"),
			}},
		}
		sections = append(sections, wire.Section{Key: "draft-actions", Items: actions})
	}
	sections = append(sections, backSection(lang))
	return tr(lang, "draft.title"), sections, nil
}

func (s *Strength) messagePage(lang, message string) (string, []wire.Section) {
	title := tr(lang, "area.title")
	text := tr(lang, "unavailable")
	if message == "not_found" {
		text = tr(lang, "not_found")
	}
	return title, []wire.Section{{Key: "message", Items: []wire.Component{
		{Type: "text", Text: text, Style: "secondary"},
	}}}
}

func backSection(lang string) wire.Section {
	return wire.Section{Key: "back", Items: []wire.Component{
		// The Health root intercepts the generic "back" action before feature
		// dispatch. This feature-scoped id reaches applyBack instead.
		navButton(tr(lang, "action.back"), "strength.back"),
	}}
}

func navButton(title, action string) wire.Component {
	return wire.Component{Type: "button", Title: title, Action: &wire.Action{ID: action}}
}

func navButtonWithValues(title, action string, values map[string]string) wire.Component {
	return wire.Component{Type: "button", Title: title, Action: &wire.Action{ID: action, Values: values}}
}

func openAction(action, key, value string) *wire.Action {
	return &wire.Action{ID: action, Values: map[string]string{key: value}}
}

func exerciseSubtitle(exercise Exercise, lang string) string {
	muscles := make([]string, 0, len(exercise.PrimaryMuscles)+len(exercise.SecondaryMuscles))
	for _, muscle := range exercise.PrimaryMuscles {
		muscles = append(muscles, muscleName(lang, muscle))
	}
	for _, muscle := range exercise.SecondaryMuscles {
		muscles = append(muscles, muscleName(lang, muscle))
	}
	return joinNames(muscles, 6)
}

func formatSet(set Set) string {
	return formatKg(set.WeightKg) + " kg × " + strconv.Itoa(set.Reps)
}

func formatDraftSet(set DraftSet) string {
	return formatKg(set.WeightKg) + " kg × " + strconv.Itoa(set.Reps)
}

func formatKg(value float64) string {
	return strconv.FormatFloat(round1(value), 'f', 1, 64)
}

func formatTime(value time.Time, location *time.Location) string {
	if value.IsZero() {
		return ""
	}
	if location == nil {
		location = time.UTC
	}
	return value.In(location).Format("2006-01-02 15:04")
}

// stripWriteControls is the final presentation gate. It removes write buttons
// and clears write actions from rows and controls; read-only navigation stays.
func stripWriteControls(view *wire.View) {
	if view == nil {
		return
	}
	for si := range view.Sections {
		kept := view.Sections[si].Items[:0]
		for _, component := range view.Sections[si].Items {
			if component.Action != nil && isWriteAction(component.Action.ID) {
				if component.Type == "button" {
					continue
				}
				component.Action = nil
			}
			actions := component.Actions[:0]
			for _, rowAction := range component.Actions {
				if !isWriteAction(rowAction.Action.ID) {
					actions = append(actions, rowAction)
				}
			}
			component.Actions = actions
			if component.Control != nil && isWriteAction(component.Control.Action.ID) {
				component.Control = nil
			}
			kept = append(kept, component)
		}
		view.Sections[si].Items = kept
	}
}
