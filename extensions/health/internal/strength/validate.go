package strength

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxDraftSets    = 40
	maxDraftNote    = 2000
	maxExerciseLen  = 120
	maxMuscleLen    = 64
	maxEquipmentLen = 64
)

func validRecordID(value string, limit int) bool {
	if value == "" || len(value) > limit || strings.TrimSpace(value) != value {
		return false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validCommandID(id CommandID) bool {
	if !validRecordID(string(id), 128) {
		return false
	}
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':' {
			continue
		}
		return false
	}
	return true
}

func newCommandID() CommandID {
	return CommandID(newOpaqueID("op"))
}

func newOpaqueID(prefix string) string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return prefix + "-" + hex.EncodeToString(raw[:])
	}
	return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
}

func validCatalogKey(key CatalogKey) bool {
	if key == "" {
		return true
	}
	if len(key) > 128 {
		return false
	}
	for _, r := range key {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			continue
		}
		return false
	}
	return true
}

func cleanSingleLine(raw string, max int) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" || utf8.RuneCountInString(value) > max {
		return "", false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return value, true
}

func cleanOptionalLine(raw string, max int) (string, bool) {
	value := strings.TrimSpace(raw)
	if utf8.RuneCountInString(value) > max {
		return "", false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return value, true
}

func cleanNote(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if utf8.RuneCountInString(value) > maxDraftNote {
		return "", false
	}
	for _, r := range value {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return value, true
}

func cleanLabels(values []string, count, maxLen int) ([]string, bool) {
	if len(values) > count {
		return nil, false
	}
	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, raw := range values {
		value, ok := cleanSingleLine(raw, maxLen)
		if !ok {
			return nil, false
		}
		key := strings.ToLower(value)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
	}
	return out, true
}

func normalizeExerciseInput(input ExerciseInput) (ExerciseInput, error) {
	name, ok := cleanSingleLine(input.Name, maxExerciseLen)
	if !ok {
		return ExerciseInput{}, ErrInvalidExercise
	}
	aliases, ok := cleanLabels(input.Aliases, 20, maxExerciseLen)
	if !ok {
		return ExerciseInput{}, ErrInvalidExercise
	}
	primary, ok := cleanLabels(input.PrimaryMuscles, 12, maxMuscleLen)
	if !ok {
		return ExerciseInput{}, ErrInvalidExercise
	}
	secondary, ok := cleanLabels(input.SecondaryMuscles, 12, maxMuscleLen)
	if !ok {
		return ExerciseInput{}, ErrInvalidExercise
	}
	equipment, ok := cleanOptionalLine(input.Equipment, maxEquipmentLen)
	if !ok {
		return ExerciseInput{}, ErrInvalidExercise
	}
	weightRule, ok := cleanOptionalLine(input.WeightRule, maxExerciseLen)
	if !ok {
		return ExerciseInput{}, ErrInvalidExercise
	}
	setting, ok := cleanOptionalLine(input.Setting, maxExerciseLen)
	if !ok {
		return ExerciseInput{}, ErrInvalidExercise
	}
	return ExerciseInput{
		Name: name, Aliases: aliases, PrimaryMuscles: primary, SecondaryMuscles: secondary,
		Equipment: equipment, WeightRule: weightRule, Setting: setting,
	}, nil
}

func validWeight(weight float64) bool {
	return !math.IsNaN(weight) && !math.IsInf(weight, 0) && weight >= 0 && weight <= 2000
}

func validateDraftSet(row DraftSet, exercises map[ExerciseID]Exercise, now time.Time) error {
	if !validRecordID(string(row.ExerciseID), 128) || !validWeight(row.WeightKg) || row.Reps < 1 || row.Reps > 1000 {
		return ErrInvalidSet
	}
	if row.At != nil {
		at := *row.At
		// Explicit times come from device or legacy input. Reject zero and
		// timestamps far outside a plausible workout window so a bad clock
		// cannot silently move a committed set out of every report. The bounds
		// are deliberately wide for manual/historical entries.
		if at.IsZero() || at.Before(now.AddDate(-10, 0, 0)) || at.After(now.Add(24*time.Hour)) {
			return ErrInvalidSet
		}
	}
	exercise, ok := exercises[row.ExerciseID]
	if !ok || exercise.DeletedAt != nil {
		return ErrInvalidSet
	}
	return nil
}

func validatePlanEntry(entry PlanEntry, exercises map[ExerciseID]Exercise) error {
	if !validRecordID(string(entry.ExerciseID), 128) || entry.Sets < 1 || entry.Sets > 50 || entry.Reps < 1 || entry.Reps > 1000 {
		return ErrInvalidPlan
	}
	exercise, ok := exercises[entry.ExerciseID]
	if !ok || exercise.DeletedAt != nil {
		return ErrInvalidPlan
	}
	return nil
}

func validateDraftBody(kind DraftKind, body DraftBody, exercises map[ExerciseID]Exercise, now time.Time) error {
	note, ok := cleanNote(body.Note)
	if !ok {
		return ErrInvalidDraft
	}
	body.Note = note
	switch kind {
	case DraftWorkout:
		if len(body.Sets) > maxDraftSets {
			return ErrInvalidDraft
		}
		for _, row := range body.Sets {
			if err := validateDraftSet(row, exercises, now); err != nil {
				return err
			}
		}
	case DraftPlan:
		if len(body.PlanEntries) > maxDraftSets {
			return ErrInvalidDraft
		}
		for _, entry := range body.PlanEntries {
			if err := validatePlanEntry(entry, exercises); err != nil {
				return err
			}
		}
	default:
		return ErrInvalidDraft
	}
	return nil
}

func validateSettlementBody(kind DraftKind, body DraftBody, exercises map[ExerciseID]Exercise, now time.Time) error {
	if err := validateDraftBody(kind, body, exercises, now); err != nil {
		return err
	}
	switch kind {
	case DraftWorkout:
		if len(body.Sets) == 0 {
			return ErrInvalidSet
		}
	case DraftPlan:
		if len(body.PlanEntries) == 0 {
			return ErrInvalidPlan
		}
	}
	return nil
}

func cloneExercise(in Exercise) Exercise {
	out := in
	out.Aliases = append([]string(nil), in.Aliases...)
	out.PrimaryMuscles = append([]string(nil), in.PrimaryMuscles...)
	out.SecondaryMuscles = append([]string(nil), in.SecondaryMuscles...)
	if in.DeletedAt != nil {
		at := *in.DeletedAt
		out.DeletedAt = &at
	}
	return out
}

func cloneDraft(in Draft) Draft {
	out := in
	out.Body.Note = in.Body.Note
	out.Body.Sets = append([]DraftSet(nil), in.Body.Sets...)
	for i := range out.Body.Sets {
		if in.Body.Sets[i].At != nil {
			at := *in.Body.Sets[i].At
			out.Body.Sets[i].At = &at
		}
	}
	out.Body.PlanEntries = append([]PlanEntry(nil), in.Body.PlanEntries...)
	if in.PlanDay != nil {
		at := *in.PlanDay
		out.PlanDay = &at
	}
	if in.SettledAt != nil {
		at := *in.SettledAt
		out.SettledAt = &at
	}
	return out
}

func cloneReceipt(in *Receipt) *Receipt {
	if in == nil {
		return nil
	}
	out := *in
	out.SetIDs = append([]SetID(nil), in.SetIDs...)
	return &out
}
